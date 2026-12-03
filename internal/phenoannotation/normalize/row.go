package normalize

import (
	"net/mail"
	"regexp"
	"strings"

	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	P "github.com/IBM/fp-go/v2/predicate"
	Str "github.com/IBM/fp-go/v2/string"
)

// Identifier formats and text normalizers.
var (
	dbsID     = regexp.MustCompile(`^DBS[0-9]{7}$`)
	phenoID   = regexp.MustCompile(`^DDPHENO:[0-9]{7}$`)
	assayID   = regexp.MustCompile(`^DDASSAY:[0-9]{7}$`)
	charID    = regexp.MustCompile(`^DDSTRAINCHAR:[0-9]{7}$`)
	envID     = regexp.MustCompile(`^DDENVIR:[0-9]{7}$`)
	envTypoID = regexp.MustCompile(`^DDDENVIR:[0-9]{7}$`)
	positive  = regexp.MustCompile(`^0*[1-9][0-9]*$`)

	nonblank  = F.Flow2(strings.TrimSpace, Str.IsNonEmpty)
	stripPMID = F.Bind2nd(strings.TrimPrefix, "PMID:")
	dropTypoD = F.Bind2nd(strings.TrimPrefix, "D")

	// correctEnv changes the observed prefix DDDENVIR: to DDENVIR:.
	correctEnv = F.Pipe1(envTypoID.MatchString, P.Fold(F.Identity[string], dropTypoD))
	// supportedAssay clears a strain characteristic ID in the assay column.
	supportedAssay = F.Pipe1(
		charID.MatchString,
		P.Fold(F.Identity[string], F.Constant1[string]("")),
	)
)

// Record predicates. Each reads directly from a normalized Record.
var (
	strainGiven   = F.Flow2(recordL.StrainID.Get, Str.IsNonEmpty)
	strainBlank   = P.Not(strainGiven)
	validStrainID = F.Flow2(recordL.StrainID.Get, dbsID.MatchString)
	validStrain   = F.Pipe1(
		F.Pipe1(strainGiven, P.And(validStrainID)),
		P.Or(F.Pipe1(strainBlank, P.And(F.Flow2(recordL.Descriptor.Get, Str.IsNonEmpty)))),
	)

	validPheno = F.Flow2(recordL.PhenoID.Get, phenoID.MatchString)
	validAssay = F.Pipe1(
		F.Flow2(recordL.AssayID.Get, Str.IsEmpty),
		P.Or(F.Flow2(recordL.AssayID.Get, assayID.MatchString)),
	)
	validEnv = F.Pipe1(
		F.Flow2(recordL.EnvID.Get, Str.IsEmpty),
		P.Or(F.Flow2(recordL.EnvID.Get, envID.MatchString)),
	)
	validPMID    = F.Flow2(recordL.PMID.Get, positive.MatchString)
	notDeleted   = F.Flow2(recordL.Deleted.Get, Str.IsEmpty)
	validCurator = F.Flow3(
		recordL.AssignedBy.Get,
		E.Eitherize1(mail.ParseAddress),
		E.IsRight[error, *mail.Address],
	)

	validRecord = F.Pipe6(
		validStrain,
		P.And(validPheno),
		P.And(validAssay),
		P.And(validEnv),
		P.And(validPMID),
		P.And(notDeleted),
		P.And(validCurator),
	)
)
