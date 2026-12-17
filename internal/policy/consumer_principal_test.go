package policy

import (
	"context"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestConsumerHumanPrincipalIsNeverHuman(t *testing.T) {
	p := ConsumerHumanPrincipal("hayley", []string{"demo"})
	if p.Kind != PrincipalConsumer || p.IsHuman || p.ID != "human:hayley" {
		t.Fatalf("ConsumerHumanPrincipal = %+v, want consumer human:hayley IsHuman=false", p)
	}
	if len(p.Projects) != 1 || p.Projects[0] != "demo" {
		t.Fatalf("Projects = %v, want [demo]", p.Projects)
	}
}

func TestConsumerReadsOnlyBoundProjects(t *testing.T) {
	ctx := context.Background()
	eng := NewEngine(model.PolicyConfig{}, nil)
	p := ConsumerHumanPrincipal("hayley", []string{"demo"})

	inScope := eng.Evaluate(ctx, Request{Principal: p, Action: ActionTicketRead, Resource: Resource{Project: "demo", Visibility: "private"}})
	if !inScope.Allowed {
		t.Fatalf("consumer should read its owned project, got %+v", inScope)
	}
	outScope := eng.Evaluate(ctx, Request{Principal: p, Action: ActionTicketRead, Resource: Resource{Project: "other", Visibility: "private"}})
	if outScope.Allowed {
		t.Fatalf("consumer must not read a private item in an unowned project, got %+v", outScope)
	}
}

func TestConsumerWithoutProjectsIsHubWideReader(t *testing.T) {
	ctx := context.Background()
	eng := NewEngine(model.PolicyConfig{}, nil)
	p := ConsumerHumanPrincipal("hayley", nil)
	if dec := eng.Evaluate(ctx, Request{Principal: p, Action: ActionProjectDiscover, Resource: Resource{Project: "anything"}}); !dec.Allowed {
		t.Fatalf("unbound consumer should discover any project, got %+v", dec)
	}
}

func TestConsumerDeniedRoadmapAndDocSync(t *testing.T) {
	ctx := context.Background()
	eng := NewEngine(model.PolicyConfig{}, nil)
	p := ConsumerHumanPrincipal("hayley", []string{"demo"})
	for _, action := range []string{ActionRoadmapSync, ActionDocSync} {
		dec := eng.Evaluate(ctx, Request{Principal: p, Action: action, Resource: Resource{Project: "demo"}})
		if dec.Allowed || dec.Effect != EffectDeny {
			t.Fatalf("consumer %s = %+v, want deny", action, dec)
		}
	}
}
