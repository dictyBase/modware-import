// Package normalize converts create workbooks for phenotype annotation into
// reviewable CSV files. It does not call a stock or an annotation service.
package normalize

import (
	"context"
	"errors"

	PR "github.com/IBM/fp-go/v2/pair"
)

//go:generate go run github.com/IBM/fp-go/v2@v2.13.3 lens --dir . --filename gen_lens.go

// Layout identifies one of the two accepted worksheet headers.
type Layout int

// The accepted layouts. LayoutUnknown marks a header that is not accepted.
const (
	LayoutUnknown Layout = iota
	LayoutShort
	LayoutExtended
)

var (
	errBadLayout = errors.New("unknown or duplicate worksheet header")
	errNoHeader  = errors.New("missing worksheet header")
	errNoSheet   = errors.New("workbook has no worksheet")
	errSpec      = errors.New("--folder and --out must not be blank")
)

// Record is one normalized row. Deleted is checked during filtering and
// omitted from the accepted CSV output.
// fp-go:Lens
type Record struct {
	StrainID   string
	Descriptor string
	PhenoID    string
	AssayID    string
	EnvID      string
	Note       string
	PMID       string
	Deleted    string
	AssignedBy string
}

// Batch holds every accepted row of one run, split into existing-strain
// and new-strain records.
// fp-go:Lens
type Batch struct {
	Existing []Record
	New      []Record
}

// Options holds the command options of one run.
// fp-go:Lens
type Options struct {
	Folder string
	Sheet  string
	Out    string
}

// Output pairs the path of one CSV file with its rows, header first.
type Output = PR.Pair[string, [][]string]

// State carries the options, the dependencies, and the results of one run.
// fp-go:Lens
type State struct {
	Context context.Context
	Options Options
	Files   []string
	Batch   Batch
}

// sheetRequest pairs the worksheet names of a workbook with the --sheet
// option.
// fp-go:Lens
type sheetRequest struct {
	Names []string
	Want  string
}
