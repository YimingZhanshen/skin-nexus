// Initial search box value for the skin library: the server prerender reads
// ?q= (skinlib_ssr.go), so the SPA must seed the same keyword instead of
// dropping a visitor who follows the SearchAction target into an empty box.
export function initialSkinlibKeyword(search) {
  try {
    const raw = new URLSearchParams(search || '').get('q')
    return raw ? raw.trim() : ''
  } catch {
    return ''
  }
}
