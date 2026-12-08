package phenotype

import (
	"context"
	"errors"
	"testing"

	E "github.com/IBM/fp-go/v2/either"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func baseState(phenoIn, createdIn, out string) State {
	var s State
	s.Context = context.Background()
	s.Options.PhenotypeInput = phenoIn
	s.Options.CreatedInput = createdIn
	s.Options.Out = out
	s.Options.InputSource = sourceFolder
	s.Options.StockHost = "127.0.0.1"
	s.Options.StockPort = "9560"
	s.Options.AnnoHost = "127.0.0.1"
	s.Options.AnnoPort = "9570"
	return s
}

func bucketState(phenoIn, createdIn, out string) State {
	s := baseState(phenoIn, createdIn, out)
	s.Options.InputSource = sourceBucket
	s.Options.S3Bucket = "dictybase"
	s.Options.S3BucketPath = "import/data/phenoannotation"
	s.Options.S3OutPath = "export/data/phenoannotation"
	s.Options.Batch = "2026-12-rdodson"
	s.Options.S3Server = "minio"
	s.Options.S3ServerPort = "9000"
	s.Options.AccessKey = "k"
	s.Options.SecretKey = "s"
	return s
}

func TestValidOptions(t *testing.T) {
	ok := baseState("phenotype.csv", "created-strain.csv", "loaded-phenotype.csv")
	_, err := E.UnwrapError(Valid(ok))
	check(t, err)

	blankCreated := stateCreatedInput.Set("")(ok)
	_, err = E.UnwrapError(Valid(blankCreated))
	check(t, err)

	bucket := bucketState("phenotype.csv", "created-strain.csv", "loaded-phenotype.csv")
	_, err = E.UnwrapError(Valid(bucket))
	check(t, err)

	_, err = E.UnwrapError(Valid(stateCreatedInput.Set("")(bucket)))
	check(t, err)

	cases := []struct {
		name string
		st   State
		want error
	}{
		{"blank phenotype input", statePhenotypeInput.Set("  ")(ok), errSpec},
		{"blank out", stateOut.Set("")(ok), errSpec},
		{"blank stock host", stateStockHost.Set("")(ok), errSpec},
		{"blank stock port", stateStockPort.Set(" ")(ok), errSpec},
		{"blank anno host", stateAnnoHost.Set("")(ok), errSpec},
		{"blank anno port", stateAnnoPort.Set("\t")(ok), errSpec},
		{"bad input source", stateInputSource.Set("ftp")(ok), errBadSource},
		{"bucket blank s3 server", stateS3Server.Set("")(bucket), errS3Spec},
		{"bucket blank s3 bucket path", stateS3BucketPath.Set("")(bucket), errS3Spec},
		{"bucket blank s3 out path", stateS3OutPath.Set("")(bucket), errS3Spec},
		{"bucket bad batch", stateBatch.Set("a/b")(bucket), errBadBatch},
		{
			"bucket path in phenotype input",
			statePhenotypeInput.Set("x/phenotype.csv")(bucket),
			errBucketName,
		},
		{
			"bucket path in created input",
			stateCreatedInput.Set("x/created-strain.csv")(bucket),
			errBucketName,
		},
		{"bucket path in out", stateOut.Set("x/out.csv")(bucket), errBucketName},
		{"out equals phenotype input", stateOut.Set("phenotype.csv")(ok), errSamePath},
		{"out equals created input", stateOut.Set("created-strain.csv")(ok), errSamePath},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := E.UnwrapError(Valid(tc.st))
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}
