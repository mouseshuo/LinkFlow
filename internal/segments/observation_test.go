package segments

import (
	"context"
	"net/http"
	"sync"
	"testing"
)

// The first worker loses an eight-byte range after three bytes. The retry
// must identify the same part and count only the missing suffix.
func TestObserveSuffix(t *testing.T) {
	data := []byte("abcdefghijklmnop")
	s, f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		start, end := interval(t, w, r, len(data))
		if start == 0 && end == 8 {
			w.Header().Set("Content-Length", "8")
			end = 3
		}
		w.WriteHeader(206)
		w.Write(data[start:end])
	})
	type completion struct {
		written int64
		ok      bool
	}
	var mu sync.Mutex
	seen := map[Request]completion{}
	ctx := WithObserver(t.Context(), func(ctx context.Context, q Request) (context.Context, func(int64, error)) {
		return ctx, func(n int64, e error) {
			mu.Lock()
			defer mu.Unlock()
			if _, ok := seen[q]; ok {
				t.Error("duplicate attempt")
			}
			seen[q] = completion{n, e == nil}
		}
	})
	if err := Fetch(ctx, s.Client(), s.URL, f, 2, nil); err != nil {
		t.Fatal(err)
	}
	checkFile(t, f, data)
	want := map[Request]completion{
		{"probe", -1, 0, 1, 1}: {0, true},
		{"part", 0, 0, 8, 1}:   {3, false},
		{"part", 0, 3, 8, 2}:   {5, true},
		{"part", 1, 8, 16, 1}:  {8, true},
	}
	if len(seen) != len(want) {
		t.Fatal(seen)
	}
	for q, w := range want {
		if seen[q] != w {
			t.Fatalf("request %+v: got %+v, want %+v", q, seen[q], w)
		}
	}
}
