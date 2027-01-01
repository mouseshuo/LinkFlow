package segments

import (
	"context"
	"net/http"
	"testing"
)

func TestMatchesProbe(t *testing.T) {
	const dest = "https://example.com/file?version=5"
	s := source{target: dest, tag: "\"v5\"", total: 1048576}
	for _, test := range []struct {
		url, tag string
		match    bool
	}{
		{dest, s.tag, true},
		{dest, "\"v6\"", false},
		{"https://example.com/other?version=5", s.tag, false},
		{"https://example.com/file?version=6", s.tag, false},
		{"https://cdn.example.com/file?version=5", s.tag, false},
		{"http://example.com/file?version=5", s.tag, false},
	} {
		r, err := http.NewRequest("GET", test.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("If-Range", test.tag)
		r.Header.Set("Range", "bytes=1-5")
		if MatchesProbe(r) {
			t.Fatal("unscoped request")
		}
		ctx := context.WithValue(r.Context(), sourceKey{}, s)
		if MatchesProbe(r.WithContext(ctx)) != test.match {
			t.Errorf("match for %s with %s", test.url, test.tag)
		}
	}
}
