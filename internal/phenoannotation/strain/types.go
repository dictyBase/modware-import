// Package strain creates stocks and adds their phenotype annotations.
package strain

import (
	"errors"

	R "github.com/IBM/fp-go/v2/record"
	"github.com/dictyBase/modware-import/internal/phenoannotation/phenotype"
)

//go:generate go run github.com/IBM/fp-go/v2@v2.13.4 lens --dir . --filename gen_lens.go

var errEmptyInput = errors.New("input CSV has no data rows")

// Record shares the normalized CSV schema with the phenotype loader.
type Record = phenotype.Record

// Created pairs a descriptor with its newly generated DBS strain ID.
// fp-go:Lens
type Created struct {
	Descriptor string
	StrainID   string
}

// Options holds the command options that only create-strains uses. The shared
// input, S3 bucket, and gRPC options are on the embedded phenotype.State.
// fp-go:Lens
type Options struct {
	Depositor      string
	Species        string
	StrainProperty string
}

// Stats holds planned, created, and skipped counts for one create-strains run.
// fp-go:Lens
type Stats struct {
	TotalStrains      int
	TotalPhenotypes   int
	CreatedStrains    int
	CreatedPhenotypes int
	SkippedPhenotypes int
}

// Connections holds the open gRPC channels and service clients for one run.
type Connections = phenotype.Connections

// Resources holds the outside resources that the Before hook opens for one run.
type Resources = phenotype.Resources

// State carries the options, dependencies, and results of one run. The
// embedded phenotype.State holds the context, the shared options, the object
// store, the service clients, the logger, and the open input stream.
// fp-go:Lens
type State struct {
	phenotype.State
	Options Options
	Groups  R.Record[string, []Record]
	Stats   Stats
}
