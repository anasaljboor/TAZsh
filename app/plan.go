package app

import (
	"context"
	"slices"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

// PlanSession lists the hops to a host and what each would try to log in with,
// touching no network and no key file (session.plan).
func (a *App) PlanSession(ctx context.Context, req *pb.SessionPlanRequest) (*pb.SessionPlan, error) {
	s, err := a.load(ctx, false)
	if err != nil {
		return nil, err
	}
	cfg, err := resolve(s, req.GetHostRef())
	if err != nil {
		return nil, err
	}
	plan := &pb.SessionPlan{}
	for _, h := range append(slices.Clone(cfg.JumpChain), cfg) {
		hop := &pb.Hop{Config: toConfig(s.c, h)}
		hop.Config.JumpChain = nil
		if a.opt.AgentSocket != "" {
			hop.Auth = append(hop.Auth, &pb.AuthStep{Kind: pb.AuthKind_AUTH_KIND_AGENT})
		}
		if h.Identity != nil {
			hop.Auth = append(hop.Auth, &pb.AuthStep{Kind: pb.AuthKind_AUTH_KIND_KEY, Identity: toIdentity(*h.Identity)})
		}
		if req.GetInteractive() {
			hop.Auth = append(hop.Auth, &pb.AuthStep{Kind: pb.AuthKind_AUTH_KIND_KEYBOARD_INTERACTIVE}, &pb.AuthStep{Kind: pb.AuthKind_AUTH_KIND_PASSWORD})
		}
		plan.Hops = append(plan.Hops, hop)
	}
	return plan, nil
}
