package strain

import (
	"fmt"
	"log/slog"

	A "github.com/IBM/fp-go/v2/array"
	arrutils "github.com/dictyBase/fp-go-loom/array"
	anno "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	"github.com/dictyBase/modware-import/internal/phenoannotation/phenotype"

	En "github.com/IBM/fp-go/v2/endomorphism"
	F "github.com/IBM/fp-go/v2/function"
	ID "github.com/IBM/fp-go/v2/identity"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	L "github.com/IBM/fp-go/v2/optics/lens"
	O "github.com/IBM/fp-go/v2/option"
	PR "github.com/IBM/fp-go/v2/pair"
	P "github.com/IBM/fp-go/v2/predicate"
	R "github.com/IBM/fp-go/v2/record"
	pb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
)

const strainResourceType = "strain"

func groupPublications(rows []Record) []string {
	return F.Pipe2(rows, A.Map(recordL.PMID.Get), A.Uniq(F.Identity[string]))
}

// fp-go:allow-struct-literal protobuf request message has no fp-go lenses
func newStrainRequest(s State, group PR.Pair[string, []Record]) *pb.NewStrain {
	opts := stateL.Options.Get(s)
	rows := PR.Tail(group)
	curator := recordL.AssignedBy.Get(rows[0]) // groups are non-empty: built by groupByDescriptor
	return &pb.NewStrain{
		Data: &pb.NewStrain_Data{
			Type: strainResourceType,
			Attributes: &pb.NewStrainAttributes{
				CreatedBy:           curator,
				UpdatedBy:           curator,
				Depositor:           optionsL.Depositor.Get(opts),
				Label:               PR.Head(group),
				Species:             optionsL.Species.Get(opts),
				Publications:        groupPublications(rows),
				DictyStrainProperty: optionsL.StrainProperty.Get(opts),
			},
		},
	}
}

func (s State) callCreateStrain(
	req *pb.NewStrain,
) IOE.IOEither[error, string] {
	return F.Pipe1(
		IOE.TryCatchError(func() (*pb.Strain, error) {
			return stateStock.Get(s).CreateStrain(StateContext.Get(s), req)
		}),
		IOE.Map[error](func(resp *pb.Strain) string {
			return resp.GetData().GetId()
		}),
	)
}

func createSpecError(desc string, err error) error {
	return fmt.Errorf("create strain %q: %w", desc, err)
}

func (s State) createOne(
	group PR.Pair[string, []Record],
) IOE.IOEither[error, []O.Option[*anno.TaggedAnnotationGroup]] {
	desc := PR.Head(group)
	return F.Pipe10(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Map[error](F.Bind2nd(newStrainRequest, group)),
		IOE.Chain(s.callCreateStrain),
		IOE.BindTo[error](F.Flow2(createdL.StrainID.Set, En.Read(Created{}))),
		IOE.LetTo[error](createdL.Descriptor.Set, desc),
		IOE.MapLeft[Created](F.Bind1st(createSpecError, desc)),
		IOE.ChainFirstConsumer[error](s.logCreated),
		IOE.Map[error](F.Bind2nd(assignStrainID, group)),
		IOE.Chain(phenotype.TraverseSeq(s.CreatePhenotype)),
	)
}

// assignStrainID sets the created strain ID on each row of the group.
func assignStrainID(c Created, group PR.Pair[string, []Record]) []Record {
	return F.Pipe2(
		group,
		PR.Tail[string, []Record],
		A.Map(F.Pipe2(c, createdL.StrainID.Get, recordL.StrainID.Set)),
	)
}

func (s State) logger() *slog.Logger {
	return F.Pipe3(
		s,
		StateLogger.Get,
		O.FromPredicate(P.IsNonZero[*slog.Logger]()),
		O.GetOrElse(slog.Default),
	)
}

// Keep the ID available if a later annotation fails.
func (s State) logCreated(c Created) {
	s.logger().
		Info("created strain", "strain_id", createdL.StrainID.Get(c),
			"descriptor", createdL.Descriptor.Get(c))
}

func totalStrains(s State) int {
	return F.Pipe2(
		s,
		stateL.Groups.Get,
		R.Size[string, []Record],
	)
}

func totalPhenotypes(s State) int {
	return F.Pipe4(
		s,
		stateL.Groups.Get,
		R.Values[string, []Record],
		A.Flatten[Record],
		A.Size[Record],
	)
}

// countPlanned sets the planned strain and phenotype totals on s.
func countPlanned(s State) State {
	return F.Pipe2(
		s,
		ID.Let(StateTotalStrains.Set, totalStrains),
		ID.Let(StateTotalPhenotypes.Set, totalPhenotypes),
	)
}

func (s State) recordCreated(
	results [][]O.Option[*anno.TaggedAnnotationGroup],
) State {
	createdStrains := A.Size(results)
	totalPhenos := F.Pipe2(
		results,
		A.Flatten[O.Option[*anno.TaggedAnnotationGroup]],
		A.Size[O.Option[*anno.TaggedAnnotationGroup]],
	)
	createdPhenos := F.Pipe3(
		results,
		A.Flatten[O.Option[*anno.TaggedAnnotationGroup]],
		arrutils.Compact[*anno.TaggedAnnotationGroup],
		A.Size[*anno.TaggedAnnotationGroup],
	)
	return F.Pipe3(
		s,
		StateCreatedStrains.Set(createdStrains),
		StateCreatedPhenotypes.Set(createdPhenos),
		StateSkippedPhenotypes.Set(totalPhenos-createdPhenos),
	)
}

// createGroups creates the strain and the phenotypes of each group sequentially
// and records the created counts on s.
func createGroups(s State) IOE.IOEither[error, State] {
	return F.Pipe4(
		s,
		stateL.Groups.Get,
		R.Collect(PR.MakePair[string, []Record]),
		phenotype.TraverseSeq(s.createOne),
		IOE.Map[error](s.recordCreated),
	)
}

// CreateStrains counts the planned work, then creates each deduplicated strain
// sequentially and records stats.
func CreateStrains(s State) IOE.IOEither[error, State] {
	return F.Pipe4(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Map[error](countPlanned),
		IOE.Chain(createGroups),
	)
}

// WithResources copies the service clients, the logger, the object store, and
// the input stream from r onto the embedded phenotype.State of s.
func WithResources(r Resources, s State) State {
	return F.Pipe2(
		StatePhenotype,
		L.Modify[State](F.Bind1st(phenotype.WithResources, r)),
		En.Read(s),
	)
}
