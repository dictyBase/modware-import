package phenotype

import (
	"fmt"
	"log/slog"
	"net"
	"strings"

	F "github.com/IBM/fp-go/v2/function"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	O "github.com/IBM/fp-go/v2/option"
	P "github.com/IBM/fp-go/v2/predicate"
	annopb "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	stockpb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

var needsWriteConn = P.Not(stateDryRun.Get)

func toProtoTermID(id string) string {
	return strings.ReplaceAll(id, ":", "_")
}

// fp-go:allow-struct-literal protobuf request message has no fp-go lenses
func newPhenotypeRequest(_ State, r Record) *annopb.NewPhenotype {
	return &annopb.NewPhenotype{
		Data: &annopb.NewPhenotype_Data{
			Type: phenotypeResourceType,
			Attributes: &annopb.NewPhenotypeAttributes{
				EntryId:     recordL.StrainID.Get(r),
				Phenotype:   toProtoTermID(recordL.PhenoID.Get(r)),
				PubmedId:    recordL.PMID.Get(r),
				Environment: toProtoTermID(recordL.EnvID.Get(r)),
				Assay:       toProtoTermID(recordL.AssayID.Get(r)),
				Note:        recordL.Note.Get(r),
				CreatedBy:   recordL.AssignedBy.Get(r),
			},
		},
	}
}

func (s State) callCreatePhenotype(
	req *annopb.NewPhenotype,
) IOE.IOEither[error, *annopb.TaggedAnnotationGroup] {
	return IOE.TryCatchError(func() (*annopb.TaggedAnnotationGroup, error) {
		return stateL.Anno.Get(s).CreatePhenotype(
			stateL.Context.Get(s),
			req,
		)
	})
}

func (s State) logger() *slog.Logger {
	return F.Pipe3(
		s,
		stateL.Logger.Get,
		O.FromPredicate(P.IsNonZero[*slog.Logger]()),
		O.GetOrElse(slog.Default),
	)
}

func (s State) logCreated(r Record, grp *annopb.TaggedAnnotationGroup) {
	s.logger().Info(
		"created phenotype",
		"group_id", grp.GetGroupId(),
		"strain_id", recordL.StrainID.Get(r),
		"pheno_id", recordL.PhenoID.Get(r),
		"pmid", recordL.PMID.Get(r),
		"assigned_by", recordL.AssignedBy.Get(r),
	)
}

// CreatePhenotype writes one row using s.Context and s.Anno.
func (s State) CreatePhenotype(r Record) IOE.IOEither[error, *annopb.TaggedAnnotationGroup] {
	return F.Pipe5(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Map[error](F.Bind2nd(newPhenotypeRequest, r)),
		IOE.Chain(s.callCreatePhenotype),
		IOE.ChainFirstConsumer[error](func(grp *annopb.TaggedAnnotationGroup) {
			s.logCreated(r, grp)
		}),
	)
}

// LoadRows executes CreatePhenotype for each row in State.Rows sequentially,
// stopping on cancel or any RPC error.
func LoadRows(s State) IOE.IOEither[error, []*annopb.TaggedAnnotationGroup] {
	return F.Pipe2(
		s,
		stateL.Rows.Get,
		TraverseSeq(s.CreatePhenotype),
	)
}

func dialGRPCError(label string, err error) error {
	return fmt.Errorf("connect %s: %w", label, err)
}

// DialGRPC opens a service connection on demand.
func DialGRPC(service, host, port string) IOE.IOEither[error, *grpc.ClientConn] {
	target := net.JoinHostPort(host, port)
	return F.Pipe1(
		IOE.TryCatchError(func() (*grpc.ClientConn, error) {
			return grpc.NewClient(
				target,
				grpc.WithTransportCredentials(insecure.NewCredentials()),
			)
		}),
		IOE.MapLeft[*grpc.ClientConn](
			F.Bind1st(dialGRPCError, fmt.Sprintf("%s gRPC %s", service, target)),
		),
	)
}

func (s State) prepareWithStockConn(conn *grpc.ClientConn) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		stateL.Stock.Set(stockpb.NewStockServiceClient(conn)),
		IOE.Of[error, State],
		IOE.Chain(CheckStrains),
	)
}

// Prepare opens the stock gRPC connection, checks that all referenced strains
// exist, and closes the connection.
func Prepare(s State) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Constant1[State](F.Pipe1(
			s.prepareWithStockConn,
			IOE.WithResource[State](
				DialGRPC("stock", stateStockHost.Get(s), stateStockPort.Get(s)),
				IOEF.Close[*grpc.ClientConn],
			),
		))),
	)
}

func (s State) loadWithAnnoConn(conn *grpc.ClientConn) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		stateL.Anno.Set(annopb.NewTaggedAnnotationServiceClient(conn)),
		IOE.Of[error, State],
		IOE.ChainFirst(LoadRows),
	)
}

func loadWithConn(s State) IOE.IOEither[error, State] {
	return F.Pipe1(
		s.loadWithAnnoConn,
		IOE.WithResource[State](
			DialGRPC("annotation", stateAnnoHost.Get(s), stateAnnoPort.Get(s)),
			IOEF.Close[*grpc.ClientConn],
		),
	)
}

// Load writes phenotype groups to the annotation service via CreatePhenotype.
// When --dry-run is set, no gRPC connection is opened.
func Load(s State) IOE.IOEither[error, State] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Pipe1(needsWriteConn, P.Fold(IOE.Of[error, State], loadWithConn))),
	)
}
