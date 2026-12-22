package phenotype

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	IOE "github.com/IBM/fp-go/v2/ioeither"
)

const testObjectKey = "dictybase/import/data/phenoannotation/2026-12-rdodson/phenotype.csv"

type ctxKey struct{}

// stubObjectStore serves objects from memory and counts the closed streams.
type stubObjectStore struct {
	objects map[string][]byte
	keys    []string
	ctxVals []any
	closed  int
}

type stubStream struct {
	io.Reader
	store *stubObjectStore
}

func (r *stubStream) Close() error {
	r.store.closed++
	return nil
}

func openStubObject(
	ctx context.Context,
	s *stubObjectStore,
	bucket, key string,
) (io.ReadCloser, error) {
	s.ctxVals = append(s.ctxVals, ctx.Value(ctxKey{}))
	s.keys = append(s.keys, bucket+"/"+key)
	data, ok := s.objects[bucket+"/"+key]
	if !ok {
		return nil, fmt.Errorf("missing object %s/%s", bucket, key)
	}
	return &stubStream{Reader: bytes.NewReader(data), store: s}, nil
}

func (s *stubObjectStore) OpenObject(
	ctx context.Context,
	bucket, key string,
) IOE.IOEither[error, io.ReadCloser] {
	return IOE.Eitherize4(openStubObject)(ctx, s, bucket, key)
}

func (s *stubObjectStore) PutFile(
	context.Context,
	string, string, string,
) IOE.IOEither[error, struct{}] {
	return IOE.Left[struct{}](errors.New("PutFile is not used"))
}

func bucketState(input string) State {
	st := baseState(input)
	st.Options.InputSource = sourceBucket
	st.Options.S3Bucket = "dictybase"
	st.Options.S3BucketPath = "import/data/phenoannotation"
	st.Options.Batch = "2026-12-rdodson"
	st.Options.S3Server = "minio"
	st.Options.S3ServerPort = "9000"
	st.Options.AccessKey = "key"
	st.Options.SecretKey = "secret"
	return st
}

func TestBucketRequirements(t *testing.T) {
	bucket := bucketState("phenotype.csv")
	cases := []struct {
		name string
		st   State
		want error
	}{
		{"missing port", stateS3Port.Set("")(bucket), errS3Spec},
		{"blank access key", stateAccessKey.Set(" ")(bucket), errS3Spec},
		{"missing secret key", stateSecretKey.Set("")(bucket), errS3Spec},
		{"missing batch", stateBatch.Set("")(bucket), errMissingBatch},
		{"input with dir", bucketState("pheno_normalize/phenotype.csv"), errBucketName},
		{"input with dot dir", bucketState("./phenotype.csv"), errBucketName},
		{"absolute input", bucketState("/phenotype.csv"), errBucketName},
		{"dot input", bucketState("."), errBucketName},
		{"dotdot input", bucketState(".."), errBucketName},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := force(EnsureStore(tc.st)); !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
		})
	}
}

func TestEnsureStore(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelled := bucketState("phenotype.csv")
	cancelled.Context = ctx
	if _, err := force(EnsureStore(cancelled)); !errors.Is(err, context.Canceled) {
		t.Fatalf("EnsureStore on cancelled context: got %v", err)
	}
	dialed, err := force(EnsureStore(bucketState("phenotype.csv")))
	check(t, err)
	if dialed == nil {
		t.Fatal("bucket mode did not dial a store")
	}
	folder, err := force(EnsureStore(baseState("phenotype.csv")))
	check(t, err)
	if folder != nil {
		t.Fatalf("folder mode returned store %T", folder)
	}
	injected := bucketState("phenotype.csv")
	injected.Store = new(stubObjectStore)
	kept, err := force(EnsureStore(injected))
	check(t, err)
	if kept != injected.Store {
		t.Fatal("bucket mode replaced the injected store")
	}
	if _, err := force(readOpened(bucketState("phenotype.csv"))); !errors.Is(err, errNoStore) {
		t.Fatalf("bucket read without store: got %v want %v", err, errNoStore)
	}
}

func TestOpenResourcesBucketModeRunsLikeFolderMode(t *testing.T) {
	store := &stubObjectStore{objects: map[string][]byte{
		testObjectKey: []byte(strings.Join(recordHeader, ",") +
			"\nDBS0000002,wasA-,DDPHENO:0000151,,,,37010470," + testCurator +
			"\nDBS0000001,axeA2,DDPHENO:0001068,DDASSAY:0000007,,n,38378453," + testCurator + "\n"),
	}}
	stockSrv := &fakeStockServer{known: map[string]bool{"DBS0000001": true, "DBS0000002": true}}
	annoSrv := &fakeAnnoServer{}
	host, port := startFakeServers(t, stockSrv, annoSrv)
	st := bucketState("phenotype.csv")
	st.Context = context.WithValue(context.Background(), ctxKey{}, "run-ctx")
	st.Store = store
	st.Options.StockHost, st.Options.StockPort = host, port
	st.Options.AnnoHost, st.Options.AnnoPort = host, port

	res, err := force(OpenResources(st, Resources{}))
	check(t, err)
	opened := WithResources(res, st)
	rows, err := force(ReadInput(opened))
	check(t, err)
	opened.Rows = rows
	_, err = force(CheckStrains(opened))
	check(t, err)
	loaded, err := force(Load(opened))
	check(t, err)
	if loaded.Stats.TotalPhenotypes != 2 || loaded.Stats.CreatedPhenotypes != 2 {
		t.Fatalf("stats = %+v, want 2 / 2", loaded.Stats)
	}
	if got := strings.Join(stockSrv.getCalls, ","); got != "DBS0000002,DBS0000001" {
		t.Fatalf("GetStrain calls = %s", got)
	}
	if len(annoSrv.createReqs) != 2 {
		t.Fatalf("createReqs = %d, want 2", len(annoSrv.createReqs))
	}
	if !slices.Equal(store.keys, []string{testObjectKey}) {
		t.Fatalf("opened keys = %v, want %s", store.keys, testObjectKey)
	}
	if !slices.Equal(store.ctxVals, []any{"run-ctx"}) {
		t.Fatalf("store did not receive the run context: %v", store.ctxVals)
	}
	if store.closed != 0 {
		t.Fatal("ReadInput closed the input stream")
	}
	_, err = force(CloseResources(res))
	check(t, err)
	if store.closed != 1 {
		t.Fatalf("input stream closed %d time(s), want 1", store.closed)
	}
}

func withFakeServers(st State, host, port string) State {
	st.Options.StockHost, st.Options.StockPort = host, port
	st.Options.AnnoHost, st.Options.AnnoPort = host, port
	return st
}

func TestOpenResourcesBucketFailuresCloseEarlierResources(t *testing.T) {
	stockSrv := &fakeStockServer{}
	host, port := startFakeServers(t, stockSrv, &fakeAnnoServer{})
	missingObject := withFakeServers(bucketState("phenotype.csv"), host, port)
	missingObject.Store = &stubObjectStore{objects: map[string][]byte{}}
	badServer := withFakeServers(bucketState("phenotype.csv"), host, port)
	badServer.Options.S3Server = "%zz"
	cases := []struct {
		name   string
		st     State
		want   error
		substr string
	}{
		{
			"bucket flags",
			stateS3Port.Set("")(withFakeServers(bucketState("phenotype.csv"), host, port)),
			errS3Spec,
			"",
		},
		{"store dial", badServer, nil, "connect S3/MinIO"},
		{
			"object open",
			missingObject,
			nil,
			"open object " + testObjectKey + ": missing object " + testObjectKey,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reader := &trackedReader{Reader: strings.NewReader("")}
			var r Resources
			r.Input = reader
			_, err := force(OpenResources(tc.st, r))
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if tc.substr != "" && (err == nil || !strings.Contains(err.Error(), tc.substr)) {
				t.Fatalf("got %v, want substring %q", err, tc.substr)
			}
			if reader.closed != 1 {
				t.Fatalf("earlier resource closed %d time(s), want 1", reader.closed)
			}
			if len(stockSrv.getCalls) != 0 {
				t.Fatalf("unexpected GetStrain calls: %v", stockSrv.getCalls)
			}
		})
	}
}
