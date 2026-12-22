package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/IBM/fp-go/v2/clock"
	"github.com/IBM/fp-go/v2/clock/testclock"
	PR "github.com/IBM/fp-go/v2/pair"
	cli "github.com/urfave/cli/v3"
)

// logUploadCase is one bucket run of a subcommand against fake servers.
type logUploadCase struct {
	name    string
	command func() *cli.Command
	start   func(t *testing.T, failRPC bool) (string, string)
	row     []string
}

func logUploadCases() []logUploadCase {
	return []logUploadCase{
		{
			"create-strains", newCreateStrainsTestCommand,
			func(t *testing.T, failRPC bool) (string, string) {
				t.Helper()
				return startFakeGRPCServer(t, &fakeCreateStrainsServer{failAnnotation: failRPC})
			},
			[]string{"", "wasA-", "DDPHENO:0000001", "", "", "", "37010470", phenoCurator},
		},
		{
			"create-phenotypes", newCreatePhenotypesTestCommand,
			func(t *testing.T, failRPC bool) (string, string) {
				t.Helper()
				srv := knownStrains()
				srv.failAnnotation = failRPC
				return startFakePhenotypeServer(t, srv)
			},
			[]string{"DBS0000001", "", "DDPHENO:0000001", "", "", "", "37010470", phenoCurator},
		},
	}
}

func (tc logUploadCase) run(t *testing.T, failRPC, failPut bool) (*fakeS3, error) {
	t.Helper()
	s3Host, s3Port, s3 := startObjectS3(t, map[string][]byte{
		"/dictybase/import/b1/phenotype.csv": phenotypeCSVBytes(t, tc.row),
	})
	s3.failPut = failPut
	host, port := tc.start(t, failRPC)
	args := phenotypeBucketArgs(host, port, s3Host, s3Port, "--s3-bucket", "dictybase")
	fixed := time.Date(2026, 12, 22, 14, 30, 5, 0, time.UTC)
	ctx := PR.Tail(clock.WithClock(testclock.New(fixed))(context.Background()))
	return s3, tc.command().Run(ctx, args)
}

func TestSuccessfulBucketRunUploadsLog(t *testing.T) {
	for _, tc := range logUploadCases() {
		t.Run(tc.name, func(t *testing.T) {
			s3, err := tc.run(t, false, false)
			if err != nil {
				t.Fatal(err)
			}
			want := "/dictybase/import/log/phenoannotation/b1/" + tc.name + "-b1-20261222-143005.log"
			body, ok := s3.uploads[want]
			if !ok || len(s3.uploads) != 1 {
				t.Fatalf("uploads = %v, want only %s", s3.uploads, want)
			}
			if !strings.Contains(body, `"msg":"`+tc.name+` summary"`) {
				t.Fatalf("log has no summary: %s", body)
			}
		})
	}
}

func TestFailedRunUploadsNoLog(t *testing.T) {
	for _, tc := range logUploadCases() {
		t.Run(tc.name, func(t *testing.T) {
			s3, err := tc.run(t, true, false)
			if err == nil || strings.Contains(err.Error(), "log upload") {
				t.Fatalf("got %v, want the annotation error only", err)
			}
			if len(s3.uploads) != 0 {
				t.Fatalf("uploads = %v, want none", s3.uploads)
			}
		})
	}
}

func TestFailedLogUploadFailsTheCommand(t *testing.T) {
	for _, tc := range logUploadCases() {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.run(t, false, true)
			if err == nil || !strings.Contains(err.Error(), "do not run this batch again") {
				t.Fatalf("got %v, want the log upload error", err)
			}
		})
	}
}
