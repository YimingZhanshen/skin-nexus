// validate.go: the pack-acceptance rules, shared by Rescan and exported so the theme
// market installer validates a package BEFORE it lands in the themes dir
// (a rejected pack must never touch the registry-visible tree).
package theme

import (
	"encoding/json"
	"fmt"
)

// ValidatePack is the whole acceptance rule for a pack: its theme.json parses,
// passes Validate, and every picture it names is among its files. Rescan,
// the installer and the packer all call it, so an accepted upload always loads.
// size reports a file's length and whether the pack has it. Errors about one value start with the theme.json line it is on.
func ValidatePack(raw []byte, dirName, hostVer string, size func(name string) (int64, bool)) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, withLine(raw, err)
	}
	if dirName == "" {
		dirName = m.ID
	}
	if err := Validate(m, dirName, hostVer); err != nil {
		return nil, withLine(raw, err)
	}
	if err := checkPhotoFiles(m, func(name string) bool { _, ok := size(name); return ok }); err != nil {
		return nil, withLine(raw, err)
	}
	if err := checkPictureFiles(m, size); err != nil {
		return nil, withLine(raw, err)
	}
	return &m, nil
}

// Validate checks the manifest alone: id matches the
// directory name (no aliasing), required fields present (theme-spec §2),
// and requires.skin_nexus satisfied by hostVer.
func Validate(m Manifest, dirName, hostVer string) error {
	if !idRe.MatchString(dirName) {
		return fmt.Errorf("theme id %q must match %s", dirName, idRe)
	}
	if m.ID != dirName {
		return fmt.Errorf("theme.json id %q != directory name %q", m.ID, dirName)
	}
	if err := checkContent(m); err != nil {
		return err
	}
	if !satisfiesRequires(m.Requires.SkinNexus, hostVer) {
		return fmt.Errorf("requires.skin_nexus %q not met by host %s", m.Requires.SkinNexus, hostVer)
	}
	return nil
}
