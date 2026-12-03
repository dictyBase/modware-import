package normalize

import (
	"strings"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	EQ "github.com/IBM/fp-go/v2/eq"
	F "github.com/IBM/fp-go/v2/function"
	O "github.com/IBM/fp-go/v2/option"
	P "github.com/IBM/fp-go/v2/predicate"
	MO "github.com/dictyBase/fp-go-loom/matchopt"
)

var (
	header10 = []string{
		"Strain ID", "ddpheno ID", "Phenotype term", "Notes", "Assay ID",
		"Assay term", "Environment ID", "Environment term", "Reference(s)",
		"Assigned By",
	}
	header12 = []string{
		"Strain ID", "Strain descriptor", "ddpheno ID", "Phenotype term",
		"Notes", "Assay ID", "Assay term", "Environment ID",
		"Environment term", "Reference(s)", "Deleted", "Assigned By",
	}
	headerAlias = strings.NewReplacer("Envirionment ID", "Environment ID")
	headerEq    = A.StrictEquals[string]()
	layoutEq    = EQ.FromStrictEquals[Layout]()

	isShortHeader    = F.Pipe1(header10, EQ.Equals(headerEq))
	isExtendedHeader = F.Pipe1(header12, EQ.Equals(headerEq))
	knownLayout      = P.Not(F.Pipe1(LayoutUnknown, EQ.Equals(layoutEq)))

	// chooseLayout compares the full header, so a duplicate header fails.
	chooseLayout = MO.Match(LayoutUnknown, []O.Kleisli[[]string, Layout]{
		MO.Const(isShortHeader, LayoutShort),
		MO.Const(isExtendedHeader, LayoutExtended),
	})

	// recordHeader is the header of phenotype.csv and new-strain.csv. It
	// follows the order of recordFields.
	recordHeader = []string{
		"strain_id", "descriptor", "pheno_id", "assay_id", "env_id",
		"note", "pmid", "assigned_by",
	}
)

// cellAt returns the cell at index i, or an empty cell when the row is
// short or i is negative.
func cellAt(cells []string, i int) string {
	return F.Pipe2(cells, A.Lookup[string](i), O.GetOrElse(F.Constant("")))
}

// Column positions in the 10-column (short) worksheet layout.
const (
	shortStrain = iota
	shortPheno
	_ // Phenotype term
	shortNote
	shortAssay
	_ // Assay term
	shortEnv
	_ // Environment term
	shortReference
	shortCurator
)

// Column positions in the 12-column (extended) worksheet layout.
const (
	extStrain = iota
	extDescriptor
	extPheno
	_ // Phenotype term
	extNote
	extAssay
	_ // Assay term
	extEnv
	_ // Environment term
	extReference
	extDeleted
	extCurator
)

// shortRecord maps a trimmed 10-column row into a normalized Record.
func shortRecord(cols []string) Record {
	return F.Pipe7(
		Record{},
		recordL.StrainID.Set(cellAt(cols, shortStrain)),
		recordL.PhenoID.Set(cellAt(cols, shortPheno)),
		recordL.AssayID.Set(supportedAssay(cellAt(cols, shortAssay))),
		recordL.EnvID.Set(correctEnv(cellAt(cols, shortEnv))),
		recordL.Note.Set(cellAt(cols, shortNote)),
		recordL.PMID.Set(stripPMID(cellAt(cols, shortReference))),
		recordL.AssignedBy.Set(cellAt(cols, shortCurator)),
	)
}

// extendedRecord maps a trimmed 12-column row into a normalized Record.
func extendedRecord(cols []string) Record {
	return F.Pipe9(
		Record{},
		recordL.StrainID.Set(cellAt(cols, extStrain)),
		recordL.Descriptor.Set(cellAt(cols, extDescriptor)),
		recordL.PhenoID.Set(cellAt(cols, extPheno)),
		recordL.AssayID.Set(supportedAssay(cellAt(cols, extAssay))),
		recordL.EnvID.Set(correctEnv(cellAt(cols, extEnv))),
		recordL.Note.Set(cellAt(cols, extNote)),
		recordL.PMID.Set(stripPMID(cellAt(cols, extReference))),
		recordL.Deleted.Set(cellAt(cols, extDeleted)),
		recordL.AssignedBy.Set(cellAt(cols, extCurator)),
	)
}

// decodeHeader trims each header cell, accepts the alias for the
// misspelled environment column, and returns the layout.
func decodeHeader(cells []string) E.Either[error, Layout] {
	return F.Pipe3(
		cells,
		A.Map(F.Flow2(strings.TrimSpace, headerAlias.Replace)),
		chooseLayout,
		E.FromPredicate(knownLayout, F.Constant1[Layout](errBadLayout)),
	)
}

// recordFields returns one CSV line of an accepted record.
func recordFields(r Record) []string {
	return []string{
		recordL.StrainID.Get(r),
		recordL.Descriptor.Get(r),
		recordL.PhenoID.Get(r),
		recordL.AssayID.Get(r),
		recordL.EnvID.Get(r),
		recordL.Note.Get(r),
		recordL.PMID.Get(r),
		recordL.AssignedBy.Get(r),
	}
}

// recordRows returns the lines of a record file, header first.
func recordRows(records []Record) [][]string {
	return F.Pipe2(records, A.Map(recordFields), A.Prepend(recordHeader))
}
