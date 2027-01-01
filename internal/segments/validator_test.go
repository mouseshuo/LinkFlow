package segments

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDateValidator(t *testing.T) {
	changed := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	for _, tc := range []struct {
		key       string
		gap       time.Duration
		entityTag string
		valid     bool
	}{
		{"enough separation", time.Hour, "", true}, {"close clocks", time.Second, "", false},
		{"no fallback for weak tags", time.Hour, "W/\"old\"", false}, {"invalid tag", time.Hour, "invalid", false},
	} {
		t.Run(tc.key, func(t *testing.T) {
			h := http.Header{}
			h.Set("Last-Modified", changed.Format(http.TimeFormat))
			h.Set("Date", changed.Add(tc.gap).Format(http.TimeFormat))
			if tc.entityTag != "" {
				h.Set("ETag", tc.entityTag)
			}
			if (validator(h) != "") != tc.valid {
				t.Fatal("invalid date qualification")
			}
		})
	}
	for _, stable := range []bool{false, true} {
		data := strings.Repeat("verified", 260000)
		var segments atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			stamp := changed
			if r.Header.Get("Range") != "bytes=0-0" {
				if r.Header.Get("If-Range") != changed.Format(http.TimeFormat) {
					t.Error("missing date condition")
				}
				segments.Add(1)
				if !stable {
					stamp = stamp.Add(time.Second)
				}
			}
			http.ServeContent(w, r, "test.bin", stamp, strings.NewReader(data))
		}))
		file, err := os.CreateTemp(t.TempDir(), "test")
		if err != nil {
			t.Fatal(err)
		}
		err = Fetch(context.Background(), server.Client(), server.URL, file, 4, nil)
		file.Close()
		server.Close()
		if (err == nil) != stable {
			t.Fatalf("validator detection failed stable=%v, err=%v", stable, err)
		}
		if stable {
			b, e := os.ReadFile(file.Name())
			if e != nil || !bytes.Equal(b, []byte(data)) || segments.Load() < 2 {
				t.Fatal("content or parallelism mismatch")
			}
		}
	}
}
