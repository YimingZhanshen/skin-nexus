package theme

import (
	"strings"
	"testing"
)

const pictured = `{
  "id": "scenes", "name": "Scenes", "version": "1.0.0",
  "photo_scenes": [
    {
      "name": "Square",
      "images": { "day": "square.webp" }
    },
    {
      "name": "Park",
      "note": "photo_scenes",
      "images": {
        "day": "park-day.webp",
        "night": "park-night.webp"
      },
      "spots": [
        { "x": 0.4, "y": 0.9, "h": 0.3 },
        { "x": 0.6, "y": 0.9, "h": 0.3 }
      ],
      "zoom": 0.8
    }
  ]
}`

// The author gets the line the bad value is on, not just the scene's name.
func TestValidatePackNamesTheLine(t *testing.T) {
	all := func(string) (int64, bool) { return 1, true }
	if _, err := ValidatePack([]byte(pictured), "scenes", "0.7.0", all); err != nil {
		t.Fatalf("a good pack was refused: %v", err)
	}
	for name, c := range map[string]struct{ old, new, want string }{
		"file name":                        {`"park-night.webp"`, `"https://cdn.example/a.png"`, "line 13:"},
		"unknown sky":                      {`"night":`, `"noon":`, "line 13:"},
		"sky in capitals, then a good one": {`"day": "park-day.webp",`, "\"DAY\": \"a.webp\",\n\"day\": \"park-day.webp\",", "line 12:"},
		"second spot":                      {`"x": 0.6`, `"x": 1.6`, "line 17:"},
		"zoom":                             {`0.8`, `0.1`, "line 19:"},
		"blank name":                       {`"Park"`, `" "`, "line 9:"},
		"name left out":                    {`"name": "Park",`, ``, "line 8:"},
		"wrong type":                       {`"zoom": 0.8`, `"zoom": "wide"`, "line 19:"},
		"syntax":                           {`"note": "photo_scenes",`, `"note": oops,`, "line 10:"},
		"lines on top":                     {`{` + "\n" + `  "id"`, "\n\n{\n" + `  "zoom": 1, "id"`, ""},
	} {
		doc := strings.Replace(pictured, c.old, c.new, 1)
		if doc == pictured {
			t.Fatalf("%s: the fixture did not change", name)
		}
		_, err := ValidatePack([]byte(doc), "scenes", "0.7.0", all)
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err == nil || !strings.HasPrefix(err.Error(), "theme.json "+c.want) {
			t.Errorf("%s: error = %v, want %s", name, err, c.want)
		}
	}

	crlf := "\r\n\r\n" + strings.ReplaceAll(pictured, "\n", "\r\n")
	_, err := ValidatePack([]byte(crlf), "scenes", "0.7.0", func(f string) (int64, bool) { return 1, f != "park-night.webp" })
	if err == nil || !strings.HasPrefix(err.Error(), "theme.json line 15:") || !strings.Contains(err.Error(), `"park-night.webp" is not in the pack`) {
		t.Errorf("missing picture = %v, want it named with line 15", err)
	}
}
