<script setup>
// UploadPage — 上传：选图、试穿、填名字、提交，下面是自己传过的全部材质。
//
// 先试穿再提交：右边的舞台读的是本机文件，这时什么都还没传出去。粗细臂按像素自动
// 识别，识别得不对可以在试穿时手动切；这只影响试穿，入库的模型由服务端重新判断。
import { ref, computed, onBeforeUnmount, inject } from 'vue'
import { useI18n } from 'vue-i18n'
import MarkdownIt from 'markdown-it'
import PluginSlot from '../components/plugin/PluginSlot.vue'
import PluginFields from '../components/plugin/PluginFields.vue'
import DOMPurify from 'dompurify'
import SkinPreview from '../components/SkinPreview.vue'
import SkyScene from '../components/SkyScene.vue'
import TexturesCard from './TexturesCard.vue'
import { uploadTexture } from '../api.js'
import { detectSkinModel } from '../skinModel.js'
import { nameFromFile } from '../textureLabel.js'
import { formatBytes } from '../format.js'
import { guard401 } from '../session.js'

const { t } = useI18n()
const goto = inject('gotoView', null)
const texCard = ref(null) // TexturesCard exposes reload(newId)

const uploadType = ref('skin')
// Read from the picked pixels, and only for the preview: the stored model is
// decided by the server on upload (server/internal/texture/model.go).
const previewModel = ref('default')
const modelChecked = ref(false)
const detectedModel = ref('default')
const justUploaded = ref(null) // 刚传好的那件，给一步直达更衣间
const uploadName = ref('')
const uploadDetail = ref('')
const uploadSource = ref('original')
const uploadSourceUrl = ref('')
// The box is labelled "set as private", so the state carries that meaning:
// binding the label to the public flag made the default tick read as "private"
// while it actually meant "public", and un-ticking it made uploads private.
const uploadPrivate = ref(false)
const detailTab = ref('edit')
const uploadProgress = ref(0)
const uploadFile = ref(null)
const fileInput = ref(null)
const uploading = ref(false)
const pageErr = ref('') // 页面级数据错误（不混进上传卡）
const uploadErr = ref('')
const uploadOk = ref('')
const uploadDup = ref(null)
const uploadPluginData = ref({})
// 选中文件的本地预览（objectURL，随选择换新、卸载时回收）
const previewURL = ref('')
const dragging = ref(false)
const glLost = ref(false)

function setPreviewFile(f) {
  if (previewURL.value) URL.revokeObjectURL(previewURL.value)
  previewURL.value = f ? URL.createObjectURL(f) : ''
  glLost.value = false
}
function clearPreview() {
  if (previewURL.value) URL.revokeObjectURL(previewURL.value)
  previewURL.value = ''
  uploadFile.value = null
  if (fileInput.value) fileInput.value.value = ''
  glLost.value = false
  modelChecked.value = false
  previewModel.value = 'default'
}
// cape has no body render — show the flat texture instead of the 3D canvas
const previewIsCape = computed(() => uploadType.value === 'cape')
const sourceNeedsURL = computed(() => uploadSource.value === 'derivative' || uploadSource.value === 'repost')

// The server states the size its upload check will actually apply
// (`max_upload_kb` from /site-config). Refusing here rather than there is the
// difference between "your file is too large" and a metered connection spent on
// bytes that were never going to land.
const siteConf = inject('siteConfig', null)
const maxUploadBytes = computed(() => {
  const kb = Number(siteConf && siteConf.value ? siteConf.value.max_upload_kb : 0)
  return kb > 0 ? kb * 1024 : 0
})
const uploadLimitText = computed(() => (maxUploadBytes.value ? formatBytes(maxUploadBytes.value) : ''))
function oversize(f) {
  return maxUploadBytes.value > 0 && f.size > maxUploadBytes.value
}

function onDrop(e) {
  dragging.value = false
  const f = e.dataTransfer.files && e.dataTransfer.files[0]
  if (!f) return
  if (oversize(f)) {
    uploadErr.value = t('dashboard.fileTooLarge', { size: uploadLimitText.value })
    return
  }
  if (fileInput.value) {
    const dt = new DataTransfer()
    dt.items.add(f)
    fileInput.value.files = dt.files
  }
  take(f)
}

// 描述的预览：markdown-it 渲染，再过 DOMPurify（服务端另有一层）
const md = new MarkdownIt({ html: false, linkify: true, typographer: false })
const detailHtml = computed(() => {
  if (!uploadDetail.value.trim()) return ''
  return DOMPurify.sanitize(md.render(uploadDetail.value))
})

async function doUpload() {
  const name = uploadName.value.trim()
  if (!uploadFile.value) { uploadErr.value = t('dashboard.pickPng'); return }
  if (!name) { uploadErr.value = t('dashboard.nameRequired'); return }
  if ([...name].length > 50) { uploadErr.value = t('dashboard.nameTooLong'); return }
  if ([...uploadDetail.value].length > 4000) { uploadErr.value = t('dashboard.detailTooLong'); return }
  if (sourceNeedsURL.value) {
    const raw = uploadSourceUrl.value.trim()
    let ok = false
    try {
      const u = new URL(raw)
      ok = (u.protocol === 'http:' || u.protocol === 'https:') && !!u.host
    } catch { ok = false }
    if (!ok) { uploadErr.value = t('dashboard.sourceUrlRequired'); return }
  }
  uploadErr.value = ''; uploadOk.value = ''; uploadDup.value = null; justUploaded.value = null
  // The visibility is decided when the request is sent; the success sentence
  // must describe that decision, not whatever the checkbox says when it lands.
  const isPrivate = uploadPrivate.value
  uploading.value = true; uploadProgress.value = 0
  try {
    const d = await uploadTexture(
      uploadType.value, uploadFile.value,
      name, uploadPluginData.value,
      {
        detail: uploadDetail.value, source: uploadSource.value,
        sourceUrl: uploadSourceUrl.value.trim(), public: !isPrivate,
        onProgress: (p) => { uploadProgress.value = p },
      },
    )
    uploadOk.value = d.created === false
      ? t('dashboard.uploadAlreadyOwned')
      : (isPrivate ? t('dashboard.uploadPrivateSuccess') : t('dashboard.uploadSuccess'))
    justUploaded.value = { type: uploadType.value }
    uploadName.value = ''
    uploadDetail.value = ''
    uploadSource.value = 'original'
    uploadSourceUrl.value = ''
    uploadPrivate.value = false
    detailTab.value = 'edit'
    clearPreview()
    // 列表按 id 倒序，新材质只在第 1 页：以前传完停在原页码，玩家看不见刚传的，
    // 于是重复上传。回到第 1 页并描边那一行——分页与描边都归纹理卡管，
    // reload 内部会把页码拨回 1。
    await texCard.value?.reload(d.id || 0)
  } catch (e) {
    if (e.data && e.data.textureId) {
      uploadDup.value = e.data
    } else if (!guard401(e)) {
      uploadErr.value = e.message
    }
  } finally { uploading.value = false; uploadProgress.value = 0 }
}

function pickFile() {
  if (fileInput.value) fileInput.value.click()
}

function onPick(e) {
  const f = e.target.files[0] || null
  if (f && oversize(f)) {
    uploadErr.value = t('dashboard.fileTooLarge', { size: uploadLimitText.value })
    if (fileInput.value) fileInput.value.value = ''
    return
  }
  take(f)
}

// 拖进来和点选的文件走同一条路：换预览、补名字、识别手臂
function take(f) {
  uploadFile.value = f
  setPreviewFile(f)
  modelChecked.value = false
  uploadErr.value = ''
  if (!f) return
  if (!uploadName.value.trim()) uploadName.value = nameFromFile(f.name)
  detectSkinModel(f).then((m) => {
    // 识别期间文件可能已经被换掉或清掉
    if (uploadFile.value !== f) return
    previewModel.value = m
    detectedModel.value = m
    modelChecked.value = true
  })
}

onBeforeUnmount(() => { if (previewURL.value) URL.revokeObjectURL(previewURL.value) })
</script>

<template>
  <div class="error" role="alert" v-if="pageErr">{{ pageErr }}</div>
  <!-- 左边填，右边试穿；窄屏时舞台在上面 -->
  <div class="card" id="upload">
    <h2>{{ t('dashboard.uploadTitle') }}</h2>
    <div class="up-grid">
      <div class="up-controls">
        <!-- 文件区合一：拖放 + 区内选择按钮（键盘可达；stop 防区点击双发） -->
        <div class="drop-zone" :class="{ over: dragging }"
             @dragover.prevent="dragging = true" @dragleave.prevent="dragging = false"
             @drop.prevent="onDrop" @click="pickFile">
          <input type="file" accept="image/png" ref="fileInput" @change="onPick" class="file-hidden" />
          <span v-if="uploadFile" class="file-name" :title="uploadFile.name">{{ uploadFile.name }}</span>
          <span v-else class="muted">{{ t('dashboard.dropHint') }}</span>
          <button type="button" class="secondary pick-file" @click.stop="pickFile">{{ t('dashboard.chooseFile') }}</button>
          <button v-if="uploadFile" class="secondary file-clear" :aria-label="t('dashboard.clearFile')" @click.stop="clearPreview">×</button>
        </div>
        <span class="field-hint">{{ t('dashboard.uploadHint') }}{{ uploadLimitText ? t('dashboard.uploadLimit', { size: uploadLimitText }) : '' }}</span>
        <div class="row">
          <label class="grow">{{ t('dashboard.materialName') }}
            <input v-model="uploadName" maxlength="50" :placeholder="t('dashboard.materialNameHint')" />
          </label>
          <!-- 类型二选一收成分段按钮：无标签浮空下拉在带标签的名称框旁太突兀 -->
          <div class="type-field">
            <span class="type-label">{{ t('dashboard.colType') }}</span>
            <div class="type-seg" role="group" :aria-label="t('dashboard.colType')">
              <label class="seg-item" :class="{ active: uploadType === 'skin' }">
                <input type="radio" name="texture-type" value="skin" v-model="uploadType" />{{ t('dashboard.typeSkin') }}
              </label>
              <label class="seg-item" :class="{ active: uploadType === 'cape' }">
                <input type="radio" name="texture-type" value="cape" v-model="uploadType" />{{ t('dashboard.typeCape') }}
              </label>
            </div>
          </div>
        </div>
        <p v-if="uploadType === 'skin'" class="muted model-hint">
          <span v-if="uploadType === 'skin' && uploadFile" class="muted model-badge">
            {{ modelChecked
              ? t('dashboard.modelDetected', { model: detectedModel === 'slim' ? t('dashboard.modelSlim') : t('dashboard.modelDefault') })
              : t('dashboard.modelChecking') }}
          </span>
          {{ t('dashboard.modelAutoHint') }}
        </p>
        <div>
          <div class="field-label">{{ t('dashboard.materialSource') }}</div>
          <div class="radio-row">
            <label><input type="radio" value="original" v-model="uploadSource" /> {{ t('dashboard.sourceOriginal') }}</label>
            <label><input type="radio" value="derivative" v-model="uploadSource" /> {{ t('dashboard.sourceDerivative') }}</label>
            <label><input type="radio" value="repost" v-model="uploadSource" /> {{ t('dashboard.sourceRepost') }}</label>
          </div>
        </div>
        <label v-if="sourceNeedsURL">{{ t('dashboard.sourceUrl') }}
          <input v-model="uploadSourceUrl" type="url" placeholder="https://" />
          <span class="muted source-hint">{{ t('dashboard.sourceUrlHint') }}</span>
        </label>
        <div class="detail-editor">
          <div class="tabs detail-tabs">
            <button type="button" class="tab" :class="{ active: detailTab === 'edit' }" @click="detailTab = 'edit'">{{ t('dashboard.detailEdit') }}</button>
            <button type="button" class="tab" :class="{ active: detailTab === 'preview' }" @click="detailTab = 'preview'">{{ t('dashboard.detailPreview') }}</button>
            <span class="muted char-count">{{ [...uploadDetail].length }} / 4000</span>
          </div>
          <textarea v-if="detailTab === 'edit'" v-model="uploadDetail" rows="6" maxlength="4000"
                    :placeholder="t('dashboard.detailHint')"></textarea>
          <div v-else class="md md-wide detail-preview">
            <div v-if="detailHtml" v-html="detailHtml"></div>
            <span v-else class="muted">{{ t('dashboard.detailEmpty') }}</span>
          </div>
        </div>
        <!-- 动作行：勾选居左、主按钮居右，进度紧随 -->
        <div class="row action-row">
          <label class="check-line"><input type="checkbox" v-model="uploadPrivate" :disabled="uploading" /> {{ t('dashboard.privateUpload') }}</label>
          <button class="upload-btn" :disabled="uploading || !uploadFile" @click="doUpload">
            {{ uploading ? t('dashboard.uploading') : t('dashboard.upload') }}
          </button>
        </div>
        <div class="upload-progress" v-if="uploading">
          <div class="bar"><i :style="{ width: uploadProgress + '%' }"></i></div>
          <span class="muted">{{ uploadProgress }}%</span>
        </div>
        <div class="error" role="alert" v-if="uploadErr">{{ uploadErr }}</div>
        <div class="error" role="alert" v-if="uploadDup">
          {{ t('dashboard.uploadDuplicate') }}
          <a :href="uploadDup.url">{{ t('dashboard.uploadExisting') }}</a>
        </div>
        <div class="success done-row" role="status" v-if="uploadOk">{{ uploadOk }}
          <button v-if="justUploaded" type="button" class="secondary" @click="goto('dashboard')">{{ t('upload.goWear') }}</button>
        </div>
        <PluginFields form="texture.upload" v-model="uploadPluginData" />
      </div>
      <div class="prev-box">
        <SkyScene />
        <template v-if="previewURL">
          <img v-if="previewIsCape || glLost" class="cape-prev" :src="previewURL" :alt="t('dashboard.colPreview')" />
          <SkinPreview v-else class="prev-view" fluid pose="walk" :zoom="0.8" :url="previewURL" :model-type="previewModel"
                       :label="t('dashboard.colPreview')" @gl-unavailable="glLost = true" />
          <div v-if="!previewIsCape && !glLost" class="seg arms" role="group" :aria-label="t('upload.arms')">
            <button type="button" :aria-pressed="previewModel === 'default' ? 'true' : 'false'" @click="previewModel = 'default'">{{ t('upload.armWide') }}</button>
            <button type="button" :aria-pressed="previewModel === 'slim' ? 'true' : 'false'" @click="previewModel = 'slim'">{{ t('upload.armSlim') }}</button>
          </div>
        </template>
        <span v-else class="prev-empty">{{ t('dashboard.previewEmpty') }}</span>
      </div>
    </div>
    <PluginSlot slot="texture.upload.after" />
  </div>

  <TexturesCard ref="texCard" :page-err="pageErr"
                @error="pageErr = $event" @choose-file="pickFile" />
</template>

<style scoped>
/* 描述预览的排版，与详情页一致 */
.md { margin-top: 8px; line-height: 1.75; font-size: var(--fs-m); }
/* Theme packs cap .md paragraphs at 34em for reading measure; the dashboard
   announcement/description cards should use the full card width. */
.md.md.md-wide :deep(p), .md.md.md-wide :deep(li) { max-width: none; }
.md :deep(h1) { font-family: var(--font-serif); font-size: var(--fs-xl); letter-spacing: .03em;
                margin: 4px 0 8px; padding-bottom: 8px; border-bottom: 1px solid var(--border); }
.md :deep(h2) { font-size: var(--fs-l); margin: 24px 0 8px; }
.md :deep(h3) { font-size: var(--fs-m); margin: 16px 0 4px; }
.md :deep(p) { margin: 8px 0; }
.md :deep(ul), .md :deep(ol) { margin: 8px 0; padding-left: 24px; }
.md :deep(li) { margin: 4px 0; }
.md :deep(a) { color: var(--jade); text-decoration: underline; text-underline-offset: 3px; }
.md :deep(a:hover) { color: var(--jade-hi); }
.md :deep(code) { background: var(--bg); padding: 2px 4px; border-radius: var(--r-s); font-size: var(--fs-xs); }
.md :deep(img) { max-width: 100%; border-radius: var(--r-m); }
.md :deep(blockquote) { margin: 8px 0; padding: 4px 16px; border-left: 3px solid var(--gold);
                color: var(--muted); }
.md :deep(strong) { color: var(--text); }
.md :deep(hr) { border: none; border-top: 1px solid var(--border); margin: 16px 0; }
.md :deep(table) { border-collapse: collapse; font-size: var(--fs-xs); margin: 8px 0; }
.md :deep(th), .md :deep(td) { border: 1px solid var(--border); padding: 8px; }
/* 上传卡 v3：双栏（控件 | 即时预览）、拖放区、披风平面图 */
.up-grid { display: grid; grid-template-columns: minmax(0, 7fr) minmax(0, 5fr); gap: 24px; align-items: stretch; }
.up-controls { display: flex; flex-direction: column; gap: 12px; }
.field-label { font-size: var(--fs-s); color: var(--muted); margin-bottom: 8px; }
.radio-row { display: flex; flex-wrap: wrap; gap: 16px; }
.radio-row label, .check-line { display: flex; gap: 8px; align-items: center; font-size: var(--fs-s); }
.source-hint { display: block; margin-top: 4px; font-size: var(--fs-xs); }
.model-badge { font-size: var(--fs-xs); }
.model-hint { margin: 0; font-size: var(--fs-xs); }
/* 类型分段按钮：与输入框同高（8px 内距 + 1px 边）；原生 radio 视觉隐藏但保焦点 */
.type-field { flex: none; margin: 12px 0 4px; }
.type-label { display: block; margin: 0; font-size: var(--fs-s); color: var(--muted); }
.type-seg { display: flex; gap: 4px; }
.seg-item {
  display: inline-flex; align-items: center; margin: 0;
  padding: 8px 16px; font-size: var(--fs-s); color: var(--muted); line-height: 16px;
  border: 1px solid var(--line-strong); border-radius: var(--r-s);
  cursor: pointer; white-space: nowrap;
  transition: color var(--t-fast) var(--ease), border-color var(--t-fast) var(--ease), background var(--t-fast) var(--ease);
}
.seg-item input { position: absolute; width: 0; height: 0; opacity: 0; }
.seg-item.active { color: var(--jade); border-color: var(--jade); background: var(--accent-wash); }
.seg-item:focus-within { outline: 2px solid var(--jade); outline-offset: 2px; }
.action-row .upload-btn { margin-left: auto; }
.detail-tabs { width: 100%; }
.detail-tabs .char-count { margin-left: auto; font-size: var(--fs-xs); }
.detail-editor textarea { width: 100%; resize: vertical; }
.detail-preview { min-height: 120px; border: 1px solid var(--border); border-radius: var(--r-m);
  padding: 12px 12px; background: var(--bg); }
.upload-progress { display: flex; align-items: center; gap: 12px; }
.upload-progress .bar { flex: 1; height: 8px; background: var(--panel-2); border-radius: 3px; overflow: hidden; }
.upload-progress .bar i { display: block; height: 100%; background: var(--accent); transition: width var(--t-fast) var(--ease); }
.drop-zone {
  display: flex; align-items: center; gap: 8px;
  border: 1px dashed var(--line-strong); border-radius: var(--r-m);
  background: var(--bg); padding: 12px; cursor: pointer; min-height: 48px;
  transition: border-color var(--t-fast) var(--ease), background var(--t-fast) var(--ease);
}
.drop-zone:hover, .drop-zone.over { border-color: var(--gold); background: var(--ink-3); }
.file-hidden { display: none; }
.drop-zone > .muted { flex: 1; }
.file-name { flex: 1 1 auto; min-width: 0; font-size: var(--fs-xs); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
label.grow { flex: 1; min-width: 0; }
.pick-file { min-height: 28px; padding: 4px 8px; font-size: var(--fs-xs); flex: none; }
.file-clear { min-height: 28px; padding: 0 8px; font-size: var(--fs-xs); flex: none; }
.prev-box {
  position: relative; display: flex; align-items: center; justify-content: center;
  min-height: 420px; overflow: hidden; border-radius: var(--r-m); background: var(--bg);
}
.prev-view, .cape-prev, .prev-empty { z-index: 1; }
.prev-empty { position: relative; margin: 16px; padding: 12px 16px; border-radius: var(--r-s); background: var(--glass-solid); font-size: var(--fs-s); }
.arms { position: absolute; z-index: 2; bottom: 16px; left: 50%; transform: translateX(-50%); background: var(--glass-solid); }
.arms button { white-space: nowrap; }
.done-row { display: flex; align-items: center; flex-wrap: wrap; gap: 12px; }
.cape-prev { position: relative; max-width: 80%; max-height: 220px; image-rendering: pixelated; }
@media (max-width: 860px) {
  .up-grid { grid-template-columns: minmax(0, 1fr); }
  .prev-box { order: -1; min-height: 280px; }
}
</style>
