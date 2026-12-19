package tests

import (
	"context"
	"sync"
	"sync/atomic"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1/atsv1connect"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
)

func (s *PostSuite) creditCount(ctx context.Context, me atsv1connect.AtsServiceClient) int32 {
	cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(s.T(), err)
	var n int32
	for _, c := range cfg.GetCredits() {
		n += c.GetCount()
	}
	return n
}

func (s *PostSuite) requireSimilar(err error, id string) {
	require.Equal(s.T(), connect.CodeAlreadyExists, connect.CodeOf(err))
	require.ErrorContains(s.T(), err, "similar_post: "+id)
}

// The answer to a post paid by a credit is lost and the poster corrects the
// form: another key and another text, still the same job. They are shown the
// post they have, and one credit is spent.
func (s *PostSuite) TestSimilarPost_CorrectedAfterLostAnswer() {
	t := s.T()
	ctx, deps, srv, conn := s.startDroppable(t)
	deps.Svc.PostLimits = repository.PostLimits{PerPosterPerDay: 10, OpenPerPoster: 10, GlobalPerDay: 1000, WaitingPerPoster: 5}
	poster, me := s.paidPoster(ctx, deps, srv)
	_, err := me.CloseMyPost(ctx, &atsv1.CloseMyPostRequest{Id: s.requirePosts(ctx, me, 1)[0].GetId()})
	require.NoError(t, err)
	s.buyCredits(ctx, deps, srv, poster, "post_30d_x3")
	create := func(change func(*atsv1.PostInput), check bool) (*atsv1.CreatePostResponse, error) {
		in := houseHelp()
		change(in)
		return withHeader(srv, poster, "Idempotency-Key", "k-"+util.IDString()).CreatePost(ctx,
			&atsv1.CreatePostRequest{Post: in, DurationDays: 30, CheckSimilar: check})
	}
	same := func(*atsv1.PostInput) {}

	// A closed post is not in the way of posting the job again.
	conn.drop.Store(true)
	_, err = create(same, true)
	require.Error(t, err)
	have := s.requirePosts(ctx, me, 2)[0].GetId()

	opened := deps.Checkout.Opened()
	for name, change := range map[string]func(*atsv1.PostInput){
		"nothing": same,
		"text":    func(p *atsv1.PostInput) { p.Description += " Own room provided." },
		"town":    func(p *atsv1.PostInput) { p.Town = "Kisumo" },
		"job":     func(p *atsv1.PostInput) { p.Occupation = "House helper" },
		"spacing": func(p *atsv1.PostInput) {
			p.Town = " kisumu"
			p.Description = "Other text about this work in the home."
		},
	} {
		_, err := create(change, true)
		s.requireSimilar(err, have)
		require.EqualValues(t, 2, s.creditCount(ctx, me), name)
	}
	require.Equal(t, opened, deps.Checkout.Opened(), "no checkout opened for a refused post")

	// Another job needs no confirmation, and a second opening is possible.
	_, err = create(func(p *atsv1.PostInput) {
		p.Occupation, p.Description = "Cook", "Cook lunch and dinner for a family of five people."
	}, true)
	require.NoError(t, err)
	_, err = create(same, false)
	require.NoError(t, err)
	s.requirePosts(ctx, me, 4)
	require.Zero(t, s.creditCount(ctx, me))
}

// The same job sent from several tabs at once, each with its own key: one
// post, one credit; the others are shown that post.
func (s *PostSuite) TestSimilarPost_TabsAtOnceSpendOneCredit() {
	t := s.T()
	ctx, deps, srv, _ := s.startDroppable(t)
	poster, me := s.paidPoster(ctx, deps, srv)
	_, err := me.CloseMyPost(ctx, &atsv1.CloseMyPostRequest{Id: s.requirePosts(ctx, me, 1)[0].GetId()})
	require.NoError(t, err)
	s.buyCredits(ctx, deps, srv, poster, "post_30d_x3")

	const tabs = 6
	var made atomic.Int32
	errs := make([]error, tabs)
	var wg sync.WaitGroup
	for i := range tabs {
		wg.Go(func() {
			_, errs[i] = withHeader(srv, poster, "Idempotency-Key", "tab-"+util.IDString()).CreatePost(ctx,
				&atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30, CheckSimilar: true})
			if errs[i] == nil {
				made.Add(1)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, made.Load())
	have := s.requirePosts(ctx, me, 2)[0].GetId()
	for _, err := range errs {
		if err != nil {
			s.requireSimilar(err, have)
		}
	}
	require.EqualValues(t, 2, s.creditCount(ctx, me))
}

// A post awaiting payment is the one to go on with, too.
func (s *PostSuite) TestSimilarPost_AwaitingPayment() {
	t := s.T()
	ctx, deps, srv, _ := s.startDroppable(t)
	_, me := s.paidPoster(ctx, deps, srv)
	in := houseHelp()
	in.Town, in.Description = "Nakuru", "Cook, clean and care for one child. Days only, weekends off."
	req := &atsv1.CreatePostRequest{Post: in, DurationDays: 30, CheckSimilar: true}
	first, err := me.CreatePost(ctx, req)
	require.NoError(t, err)
	require.Equal(t, "awaiting_payment", first.GetPost().GetStatus())
	_, err = me.CreatePost(ctx, req)
	s.requireSimilar(err, first.GetPost().GetId())
	require.Equal(t, 1, deps.Checkout.Opened())
}
