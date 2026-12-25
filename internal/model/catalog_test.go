package model

import "testing"

func TestNormalizeCatalog(t *testing.T) {
	desc, tags, err := NormalizeCatalog("  speech service  ", []string{" tts ", "asr"})
	if err != nil {
		t.Fatal(err)
	}
	if desc != "speech service" || len(tags) != 2 || tags[0] != "asr" || tags[1] != "tts" {
		t.Fatalf("catalog = %q %v", desc, tags)
	}
}

func TestNormalizeCatalogRejectsInvalid(t *testing.T) {
	cases := []struct {
		desc string
		tags []string
	}{
		{desc: string(make([]rune, MaxDescriptionRunes+1))},
		{tags: []string{"a", "a"}},
		{tags: []string{""}},
		{tags: []string{string(make([]rune, MaxTagRunes+1))}},
	}
	for _, tc := range cases {
		if _, _, err := NormalizeCatalog(tc.desc, tc.tags); err == nil {
			t.Fatalf("NormalizeCatalog(%q, %v) succeeded", tc.desc, tc.tags)
		}
	}
	tooMany := make([]string, MaxTagListItems+1)
	for i := range tooMany {
		tooMany[i] = string(rune('a' + i%26))
	}
	if _, _, err := NormalizeCatalog("", tooMany); err == nil {
		t.Fatal("too many tags accepted")
	}
}
