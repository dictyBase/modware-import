package strain

import (
	"context"
	"fmt"
	"net"
	"regexp"

	E "github.com/IBM/fp-go/v2/either"
	F "github.com/IBM/fp-go/v2/function"
	IO "github.com/IBM/fp-go/v2/io"
	IOE "github.com/IBM/fp-go/v2/ioeither"
	IOEF "github.com/IBM/fp-go/v2/ioeither/file"
	pb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

const (
	strainResourceType = "strain"
	// createdTemplate logs each new DBS ID at once, so that the job log keeps
	// every created strain when a later RPC or the output write fails.
	createdTemplate = `created strain_id={{.StrainID}} descriptor={{printf "%q" .Descriptor}}`
)

var dbsID = regexp.MustCompile("^DBS[0-9]{7}$")

func dialError(target string, err error) error {
	return fmt.Errorf("connect stock gRPC %s: %w", target, err)
}

// Dial lazily opens a gRPC connection to the configured stock service.
func Dial(s State) IOE.IOEither[error, *grpc.ClientConn] {
	target := net.JoinHostPort(stateHost.Get(s), statePort.Get(s))
	return F.Pipe1(
		IOE.TryCatchError(func() (*grpc.ClientConn, error) {
			return grpc.NewClient(
				target,
				grpc.WithTransportCredentials(insecure.NewCredentials()),
			)
		}),
		IOE.MapLeft[*grpc.ClientConn](F.Bind1st(dialError, target)),
	)
}

func newStrainRequest(opts Options, spec Spec) *pb.NewStrain {
	attrs := new(pb.NewStrainAttributes)
	attrs.CreatedBy = specL.CreatedBy.Get(spec)
	attrs.UpdatedBy = specL.CreatedBy.Get(spec)
	attrs.Depositor = optionsL.Depositor.Get(opts)
	attrs.Label = specL.Descriptor.Get(spec)
	attrs.Species = optionsL.Species.Get(opts)
	attrs.Publications = specL.Publications.Get(spec)
	attrs.DictyStrainProperty = optionsL.StrainProperty.Get(opts)

	data := new(pb.NewStrain_Data)
	data.Type = strainResourceType
	data.Attributes = attrs

	req := new(pb.NewStrain)
	req.Data = data
	return req
}

func callCreateStrain(
	ctx context.Context,
	client pb.StockServiceClient,
	req *pb.NewStrain,
) IOE.IOEither[error, *pb.Strain] {
	return IOE.TryCatchError(func() (*pb.Strain, error) {
		return client.CreateStrain(ctx, req)
	})
}

func badResponseError(got string) error {
	return fmt.Errorf("%w: got %q", errBadResponse, got)
}

func validateStrainID(resp *pb.Strain) E.Either[error, string] {
	return F.Pipe3(
		resp,
		(*pb.Strain).GetData,
		(*pb.Strain_Data).GetId,
		E.FromPredicate(dbsID.MatchString, badResponseError),
	)
}

func createSpecError(desc string, err error) error {
	return fmt.Errorf("create strain %q: %w", desc, err)
}

func toCreated(desc, id string) Created {
	return F.Pipe2(
		Created{},
		createdL.Descriptor.Set(desc),
		createdL.StrainID.Set(id),
	)
}

func (s State) createOne(spec Spec) IOE.IOEither[error, Created] {
	desc := specL.Descriptor.Get(spec)
	return F.Pipe7(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Constant1[State](callCreateStrain(
			stateL.Context.Get(s),
			stateL.Client.Get(s),
			newStrainRequest(stateL.Options.Get(s), spec),
		))),
		IOE.ChainEitherK(validateStrainID),
		IOE.Map[error](F.Bind1st(toCreated, desc)),
		IOE.ChainFirstIOK[error](IO.PrintGo[Created](createdTemplate)),
		IOE.MapLeft[Created](F.Bind1st(createSpecError, desc)),
	)
}

// CreateStrains creates each deduplicated strain sequentially in order.
func CreateStrains(s State) IOE.IOEither[error, []Created] {
	return F.Pipe2(
		s,
		stateL.Specs.Get,
		IOE.TraverseArraySeq(s.createOne),
	)
}

func (s State) createWithConn(conn *grpc.ClientConn) IOE.IOEither[error, []Created] {
	return F.Pipe2(
		s,
		stateL.Client.Set(pb.NewStockServiceClient(conn)),
		CreateStrains,
	)
}

// CreateWithDial opens a managed gRPC connection, creates all deduplicated
// strains sequentially, and closes the connection with IOEF.Close.
func CreateWithDial(s State) IOE.IOEither[error, []Created] {
	return F.Pipe3(
		s,
		IOE.Of[error, State],
		IOE.ChainEitherK(liveState),
		IOE.Chain(F.Constant1[State](F.Pipe1(
			s.createWithConn,
			IOE.WithResource[[]Created](Dial(s), IOEF.Close[*grpc.ClientConn]),
		))),
	)
}
