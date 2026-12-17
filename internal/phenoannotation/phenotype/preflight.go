package phenotype

import (
	"fmt"

	A "github.com/IBM/fp-go/v2/array"
	E "github.com/IBM/fp-go/v2/either"
	EQ "github.com/IBM/fp-go/v2/eq"
	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	P "github.com/IBM/fp-go/v2/predicate"
	T "github.com/IBM/fp-go/v2/tuple"
	predarrays "github.com/dictyBase/fp-go-loom/predicate/array"
	"github.com/dictyBase/fp-go-loom/strutils"
	stockpb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	strainCheckL    = MakeStrainCheckLenses()
	isMissingStrain = P.Not(strainCheckL.Found.Get)

	grpcCodeEq = EQ.FromStrictEquals[codes.Code]()
	isNotFound = F.Flow2(status.Code, F.Bind1st(grpcCodeEq.Equals, codes.NotFound))
)

// fp-go:allow-struct-literal protobuf request message has no fp-go lenses
func stockIDRequest(id string) *stockpb.StockId {
	return &stockpb.StockId{Id: id}
}

func makeStrainCheck(id string, found bool) StrainCheck {
	return F.Pipe2(StrainCheck{}, strainCheckL.ID.Set(id), strainCheckL.Found.Set(found))
}

func joinSentinelErr(sentinel error, items []string) error {
	return fmt.Errorf("%w: %s", sentinel, strutils.JoinComma(items))
}

func appendNext[In, Out any](
	step T.Tuple2[IOE.Kleisli[error, In, Out], In],
	xs []Out,
) IOE.IOEither[error, []Out] {
	return F.Pipe1(
		step.F1(step.F2),
		IOE.Map[error](F.Bind1st(A.Append[Out], xs)),
	)
}

// TraverseSeq runs f sequentially and stops on the first error.
// IOE.TraverseArraySeq is applicative and runs every item even after a failure.
func TraverseSeq[In, Out any](f IOE.Kleisli[error, In, Out]) IOE.Kleisli[error, []In, []Out] {
	return A.Reduce(
		func(acc IOE.IOEither[error, []Out], item In) IOE.IOEither[error, []Out] {
			return F.Pipe1(
				acc,
				IOE.Chain(F.Bind1st(appendNext[In, Out], T.MakeTuple2(f, item))),
			)
		},
		IOE.Of[error](A.Empty[Out]()),
	)
}

func getStrainErr(id string, err error) error {
	return fmt.Errorf("get strain %s: %w", id, err)
}

func recoverMissingStrain(id string, err error) IOE.IOEither[error, StrainCheck] {
	return F.Pipe1(
		err,
		F.Pipe1(
			isNotFound,
			P.Fold(
				F.Flow2(F.Bind1st(getStrainErr, id), IOE.Left[StrainCheck, error]),
				F.Constant1[error](IOE.Of[error](makeStrainCheck(id, false))),
			),
		),
	)
}

func (s State) checkOneStrain(id string) IOE.IOEither[error, StrainCheck] {
	return F.Pipe5(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Constant1[State](IOE.TryCatchError(func() (*stockpb.Strain, error) {
			return stateL.Stock.Get(s).GetStrain(stateL.Context.Get(s), stockIDRequest(id))
		}))),
		IOE.Map[error](F.Constant1[*stockpb.Strain](makeStrainCheck(id, true))),
		IOE.OrElse(F.Bind1st(recoverMissingStrain, id)),
	)
}

func requireFoundStrains(checks []StrainCheck) E.Either[error, []StrainCheck] {
	return F.Pipe4(
		checks,
		A.Filter(isMissingStrain),
		A.Map(strainCheckL.ID.Get),
		E.FromPredicate(
			predarrays.LenEq[string](0),
			F.Bind1st(joinSentinelErr, errMissingStrains),
		),
		E.Map[error](F.Constant1[[]string](checks)),
	)
}

// checkRowStrains checks each unique strain_id of the rows of s in file
// sequence.
func checkRowStrains(s State) IOE.IOEither[error, []StrainCheck] {
	return F.Pipe4(
		s,
		stateL.Rows.Get,
		A.Map(recordL.StrainID.Get),
		A.StrictUniq[string],
		TraverseSeq(s.checkOneStrain),
	)
}

// CheckStrains verifies that every unique strain_id in State.Rows exists in the
// stock service. Missing strains are reported together; other RPC errors stop at once.
func CheckStrains(s State) IOE.IOEither[error, State] {
	return F.Pipe5(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(checkRowStrains),
		IOE.ChainEitherK(requireFoundStrains),
		IOE.Map[error](F.Constant1[[]StrainCheck](s)),
	)
}
