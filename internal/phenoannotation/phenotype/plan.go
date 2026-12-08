package phenotype

import (
	A "github.com/IBM/fp-go/v2/array"
	F "github.com/IBM/fp-go/v2/function"
	O "github.com/IBM/fp-go/v2/option"
	P "github.com/IBM/fp-go/v2/predicate"
	R "github.com/IBM/fp-go/v2/record"
	T "github.com/IBM/fp-go/v2/tuple"
	predord "github.com/dictyBase/fp-go-loom/predicate/ord"
)

type (
	labelIndex  map[string]string
	skipContext = T.Tuple2[Record, planAcc]
	addContext  = T.Tuple3[Record, string, planAcc]
)

func makePlanned(r Record, rank int64, status string) Planned {
	return F.Pipe3(
		Planned{},
		plannedL.Record.Set(r),
		plannedL.Rank.Set(rank),
		plannedL.Status.Set(status),
	)
}

func currentExisting(acc planAcc, strainID string) Existing {
	return F.Pipe2(
		planAccL.Seen.Get(acc),
		R.Lookup[Existing](strainID),
		O.GetOrElse(F.Constant(Existing{})),
	)
}

func advanceExisting(key string, cur Existing) Existing {
	return F.Pipe2(
		cur,
		existingL.NextRank.Set(existingL.NextRank.Get(cur)+1),
		existingL.Keys.Set(A.Append(existingL.Keys.Get(cur), key)),
	)
}

func appendSkipped(ctx skipContext, _ Existing) planAcc {
	return F.Pipe1(
		ctx.F2,
		planAccL.Out.Set(A.Append(planAccL.Out.Get(ctx.F2), makePlanned(ctx.F1, 0, statusSkipped))),
	)
}

func appendCreated(ctx addContext, cur Existing) planAcc {
	strainID := recordL.StrainID.Get(ctx.F1)
	rank := existingL.NextRank.Get(cur)
	return F.Pipe2(
		ctx.F3,
		planAccL.Seen.Set(F.Pipe1(
			planAccL.Seen.Get(ctx.F3),
			R.UpsertAt(strainID, advanceExisting(ctx.F2, cur)),
		)),
		planAccL.Out.Set(A.Append(
			planAccL.Out.Get(ctx.F3),
			makePlanned(ctx.F1, rank, statusCreated),
		)),
	)
}

func (labels labelIndex) stepPlan(acc planAcc, r Record) planAcc {
	key := rowKey(labels, r)
	return F.Pipe1(
		currentExisting(acc, recordL.StrainID.Get(r)),
		F.Pipe1(
			F.Flow2(existingL.Keys.Get, A.Any(predord.StrEq(key))),
			P.Fold(
				F.Bind1st(appendCreated, T.MakeTuple3(r, key, acc)),
				F.Bind1st(appendSkipped, T.MakeTuple2(r, acc)),
			),
		),
	)
}

// BuildPlan assigns a status (created or skipped) and per-strain rank to each
// input row without mutating the caller's existing map.
func BuildPlan(
	rows []Record,
	labels map[string]string,
	existing map[string]Existing,
) []Planned {
	return F.Pipe2(
		rows,
		A.Reduce(
			labelIndex(labels).stepPlan,
			F.Pipe2(
				planAcc{},
				planAccL.Seen.Set(F.Pipe1(existing, R.Clone[string](F.Identity[Existing]))),
				planAccL.Out.Set(A.Empty[Planned]()),
			),
		),
		planAccL.Out.Get,
	)
}
