package phenotype

import (
	"context"
	"fmt"
	"net"
	"sync"
	"testing"

	annopb "github.com/dictyBase/go-genproto/dictybaseapis/annotation"
	stockpb "github.com/dictyBase/go-genproto/dictybaseapis/stock"
	"google.golang.org/grpc"
	channelzpb "google.golang.org/grpc/channelz/grpc_channelz_v1"
	channelzsvc "google.golang.org/grpc/channelz/service"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

type fakeStockServer struct {
	stockpb.UnimplementedStockServiceServer
	mu       sync.Mutex
	known    map[string]bool
	getCalls []string
	forceErr error
}

func (s *fakeStockServer) GetStrain(
	_ context.Context,
	req *stockpb.StockId,
) (*stockpb.Strain, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getCalls = append(s.getCalls, req.GetId())
	if s.forceErr != nil {
		return nil, s.forceErr
	}
	if !s.known[req.GetId()] {
		return nil, status.Error(codes.NotFound, "strain not found")
	}
	return &stockpb.Strain{
		Data: &stockpb.Strain_Data{
			Type: "strain",
			Id:   req.GetId(),
		},
	}, nil
}

type fakeAnnoServer struct {
	annopb.UnimplementedTaggedAnnotationServiceServer
	mu          sync.Mutex
	existing    map[string]bool
	nextRank    map[string]int64
	createReqs  []*annopb.NewPhenotype
	groups      []*annopb.TaggedAnnotationGroup
	failAt      int
	failErr     error
	nextGroupID int
	// obsoleteTags holds proto term IDs (DDPHENO_0000001) that
	// CreatePhenotype rejects with NOT_FOUND, as the real service does for
	// obsolete terms.
	obsoleteTags map[string]bool
}

func fakePhenoKey(entryID, pheno, pmid string) string {
	return entryID + "|" + pheno + "|" + pmid
}

func (s *fakeAnnoServer) CreatePhenotype(
	_ context.Context,
	req *annopb.NewPhenotype,
) (*annopb.TaggedAnnotationGroup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.createReqs = append(s.createReqs, req)
	if s.failAt > 0 && len(s.createReqs) == s.failAt {
		if s.failErr != nil {
			return nil, s.failErr
		}
		return nil, status.Error(codes.Internal, "injected create phenotype failure")
	}
	attrs := req.GetData().GetAttributes()
	for _, tag := range []string{attrs.GetPhenotype(), attrs.GetAssay(), attrs.GetEnvironment()} {
		if s.obsoleteTags[tag] {
			return nil, status.Errorf(codes.NotFound, "annotation tag %s not found", tag)
		}
	}
	key := fakePhenoKey(attrs.GetEntryId(), attrs.GetPhenotype(), attrs.GetPubmedId())
	if s.existing == nil {
		s.existing = make(map[string]bool)
	}
	if s.existing[key] {
		return nil, status.Error(codes.AlreadyExists, "phenotype already exists")
	}
	s.existing[key] = true
	if s.nextRank == nil {
		s.nextRank = make(map[string]int64)
	}
	rank := s.nextRank[attrs.GetEntryId()]
	s.nextRank[attrs.GetEntryId()] = rank + 1
	s.nextGroupID++
	grp := &annopb.TaggedAnnotationGroup{
		GroupId: fmt.Sprintf("grp-%d", s.nextGroupID),
		Data: []*annopb.TaggedAnnotationGroup_Data{
			{
				Type: "annotation",
				Id:   fmt.Sprintf("anno-%d", s.nextGroupID),
				Attributes: &annopb.TaggedAnnotationAttributes{
					EntryId:   attrs.GetEntryId(),
					Tag:       attrs.GetPhenotype(),
					CreatedBy: attrs.GetCreatedBy(),
					Rank:      rank,
				},
			},
		},
	}
	s.groups = append(s.groups, grp)
	return grp, nil
}

func startFakeServers(
	t *testing.T,
	stock *fakeStockServer,
	anno *fakeAnnoServer,
) (string, string) {
	t.Helper()
	var lc net.ListenConfig
	lis, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	check(t, err)
	gs := grpc.NewServer()
	stockpb.RegisterStockServiceServer(gs, stock)
	annopb.RegisterTaggedAnnotationServiceServer(gs, anno)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = gs.Serve(lis)
	}()
	t.Cleanup(func() {
		gs.Stop()
		<-done
	})
	host, port, err := net.SplitHostPort(lis.Addr().String())
	check(t, err)
	return host, port
}

func dialFakeClients(
	t *testing.T,
	stock *fakeStockServer,
	anno *fakeAnnoServer,
) (stockpb.StockServiceClient, annopb.TaggedAnnotationServiceClient) {
	t.Helper()
	host, port := startFakeServers(t, stock, anno)
	conn, err := grpc.NewClient(
		net.JoinHostPort(host, port),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	check(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return stockpb.NewStockServiceClient(conn), annopb.NewTaggedAnnotationServiceClient(conn)
}

// startChannelz serves the channelz service of this test process and returns a
// client for it. Importing the channelz service package turns channelz on, so
// the client lists each open gRPC client channel, also the channels that the
// code under test does not return.
func startChannelz(t *testing.T) channelzpb.ChannelzClient {
	t.Helper()
	var lc net.ListenConfig
	lis, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	check(t, err)
	gs := grpc.NewServer()
	channelzsvc.RegisterChannelzServiceToServer(gs)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = gs.Serve(lis)
	}()
	conn, err := grpc.NewClient(
		lis.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	check(t, err)
	t.Cleanup(func() {
		_ = conn.Close()
		gs.Stop()
		<-done
	})
	return channelzpb.NewChannelzClient(conn)
}

// openChannels counts the open gRPC client channels for target.
func openChannels(t *testing.T, cz channelzpb.ChannelzClient, target string) int {
	t.Helper()
	resp, err := cz.GetTopChannels(context.Background(), &channelzpb.GetTopChannelsRequest{})
	check(t, err)
	if !resp.GetEnd() {
		t.Fatal("channelz returned a partial channel list")
	}
	count := 0
	for _, ch := range resp.GetChannel() {
		if ch.GetData().GetTarget() == target {
			count++
		}
	}
	return count
}
