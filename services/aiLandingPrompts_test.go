package services

import "testing"

func TestParsePromptList(t *testing.T) {
	got, err := parsePromptList("```json\n[\"STYLE: a [x]\", \"b\"]\n```", 2)
	if err != nil || len(got) != 2 || got[0] != "STYLE: a [x]" {
		t.Fatalf("got %v %v", got, err)
	}
	for _, bad := range []string{"no array", `["only one"]`, "]["} {
		if _, err := parsePromptList(bad, 2); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}

func TestParseImageResponse(t *testing.T) {
	img, mime, err := parseImageResponse([]byte(`{"data":[{"b64_json":"aGk=","media_type":"image/jpeg"}]}`))
	if err != nil || string(img) != "hi" || mime != "image/jpeg" {
		t.Fatalf("got %q %q %v", img, mime, err)
	}
	if _, _, err := parseImageResponse([]byte(`{"data":[]}`)); err != ErrNoImageGenerated {
		t.Fatalf("got %v", err)
	}
}
