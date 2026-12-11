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
	// obsoleteTags and missingTags hold proto term IDs (DDPHENO_0000001).
	// Every other tag is active.
	obsoleteTags map[string]bool
	missingTags  map[string]bool
	tagReqs      []*annopb.TagRequest
	tagErr       error
}

func (s *fakeAnnoServer) GetAnnotationTag(
	_ context.Context,
	req *annopb.TagRequest,
) (*annopb.AnnotationTag, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tagReqs = append(s.tagReqs, req)
	if s.tagErr != nil {
		return nil, s.tagErr
	}
	if s.missingTags[req.GetName()] {
		return nil, status.Errorf(codes.NotFound, "annotation tag %s not found", req.GetName())
	}
	return &annopb.AnnotationTag{
		Id:         req.GetName(),
		Ontology:   req.GetOntology(),
		IsObsolete: s.obsoleteTags[req.GetName()],
	}, nil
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

// createCount returns the number of CreatePhenotype calls under the lock.
func (s *fakeAnnoServer) createCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.createReqs)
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
