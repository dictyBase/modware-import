package objstore_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	E "github.com/IBM/fp-go/v2/either"
	"github.com/dictyBase/modware-import/internal/phenoannotation/objstore"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// slowS3 answers bucket-location lookups at once and holds every object
// request until the client cancels, the test releases it, or 4 seconds pass.
type slowS3 struct{ release chan struct{} }

func (s slowS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("location") {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(
			w,
			`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`,
		)
		return
	}
	select {
	case <-r.Context().Done():
	case <-s.release:
	case <-time.After(4 * time.Second):
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestMinioStoreHonorsContext(t *testing.T) {
	handler := slowS3{release: make(chan struct{})}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(handler.release) })
	host, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	check(t, err)
	store, err := E.UnwrapError(objstore.Dial(host, port, "k", "s")())
	check(t, err)

	readCtx, cancelRead := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancelRead()
	start := time.Now()
	stream, err := store.OpenObject(
		readCtx,
		"dictybase",
		"import/data/phenoannotation/b1/new-strain.csv",
	)
	if err == nil {
		var buf [1]byte
		_, err = stream.Read(buf[:])
		_ = stream.Close()
	}
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("OpenObject ignored context: err=%v elapsed=%s", err, time.Since(start))
	}

	putCtx, cancelPut := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancelPut()
	start = time.Now()
	err = store.PutObject(
		putCtx,
		"dictybase",
		"export/data/phenoannotation/b1/out.csv",
		[]byte("a"),
	)
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("PutObject ignored context: err=%v elapsed=%s", err, time.Since(start))
	}

	statCtx, cancelStat := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancelStat()
	start = time.Now()
	_, err = store.ObjectExists(statCtx, "dictybase", "export/data/phenoannotation/b1/out.csv")
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("ObjectExists ignored context: err=%v elapsed=%s", err, time.Since(start))
	}
}

func TestMinioObjectExists(t *testing.T) {
	var headStatus int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("location") {
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(
				w,
				`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`,
			)
			return
		}
		if headStatus == http.StatusOK {
			w.Header().Set("Content-Length", "0")
			w.Header().Set("Last-Modified", "Mon, 02 Jan 2006 15:04:05 GMT")
			w.Header().Set("ETag", `"abc"`)
		}
		w.WriteHeader(headStatus)
	}))
	t.Cleanup(srv.Close)

	host, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	check(t, err)
	store, err := E.UnwrapError(objstore.Dial(host, port, "k", "s")())
	check(t, err)

	key := "export/data/phenoannotation/2026-12-rdodson/created-strain.csv"
	headStatus = http.StatusNotFound
	exists, err := store.ObjectExists(context.Background(), "dictybase", key)
	if err != nil || exists {
		t.Fatalf("404 HEAD: got (%v, %v) want (false, nil)", exists, err)
	}

	headStatus = http.StatusOK
	exists, err = store.ObjectExists(context.Background(), "dictybase", key)
	if err != nil || !exists {
		t.Fatalf("200 HEAD: got (%v, %v) want (true, nil)", exists, err)
	}

	headStatus = http.StatusForbidden
	exists, err = store.ObjectExists(context.Background(), "dictybase", key)
	if err == nil || exists {
		t.Fatalf("403 HEAD: got (%v, %v) want (false, non-nil error)", exists, err)
	}
}
