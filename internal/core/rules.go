package core

import (
	"fmt"

	"github.com/Soo-de/suiro/internal/model"
)

// checkRules errors for a rule set core cannot evaluate: a forbidden entry of
// another kind or without ports, a port range with From > To or an
// undeclared protocol, an unknown hygiene check, a mode other than "", warn
// or block, an empty rule ID, or one ID used by two rules.
func checkRules(r model.RuleSet) error {
	ids := make(map[string]bool, len(r.Forbidden)+len(r.Hygiene))
	use := func(id string) error {
		if id == "" {
			return fmt.Errorf("rule set: a rule has an empty ID")
		}
		if ids[id] {
			return fmt.Errorf("rule set: rule ID %q is used twice", id)
		}
		ids[id] = true
		return nil
	}
	for _, e := range r.Forbidden {
		if err := use(e.ID); err != nil {
			return err
		}
		if e.Kind != model.ExpectForbidden {
			return fmt.Errorf("rule set: forbidden rule %q has kind %q", e.ID, e.Kind)
		}
		switch e.Mode {
		case "", model.ModeWarn, model.ModeBlock:
		default:
			return fmt.Errorf("rule set: rule %q has mode %q", e.ID, e.Mode)
		}
		if len(e.Ports) == 0 {
			return fmt.Errorf("rule set: forbidden rule %q has no ports", e.ID)
		}
		for _, p := range e.Ports {
			switch p.Protocol {
			case model.ProtocolTCP, model.ProtocolUDP, model.ProtocolAll:
			default:
				return fmt.Errorf("rule set: rule %q has a port range of protocol %q", e.ID, p.Protocol)
			}
			if p.From > p.To {
				return fmt.Errorf("rule set: rule %q has a port range from %d to %d", e.ID, p.From, p.To)
			}
		}
	}
	for _, h := range r.Hygiene {
		if err := use(h.ID); err != nil {
			return err
		}
		switch h.Check {
		case model.CheckHostNetworkPod, model.CheckNamespaceWithoutPolicy, model.CheckShadowedRule:
		default:
			return fmt.Errorf("rule set: hygiene rule %q has unknown check %q", h.ID, h.Check)
		}
	}
	return nil
}
