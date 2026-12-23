package antigravity

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
	"github.com/jovemcleb/simple-orchestrator/internal/runtime"
)

// agyRole is one half of an Orchestrator (planner or executor).
type agyRole struct {
	label string // accepted by the "orchestrator" settings key
	slug  string // reported in transcript.jsonl
}

var orchestratorExecutor = agyRole{label: "Gemini Helium", slug: "gemini-helium"}

func orchestratorPlanner(model string) (agyRole, bool) {
	switch model {
	case protocol.AntigravityOrchestratorNeon:
		return agyRole{label: "Gemini Neon", slug: "gemini-4-neon"}, true
	case protocol.AntigravityOrchestratorCarbon:
		return agyRole{label: "Gemini Carbon", slug: "gemini-4-carbon"}, true
	}
	return agyRole{}, false
}

// roleLabel formats a role the way agy expects it, e.g. "Gemini Neon (Low)".
// Slugs such as "gemini-4-neon-low" are silently ignored there: the CLI falls
// back to its default planner at high effort.
func roleLabel(r agyRole, effort string) string {
	return fmt.Sprintf("%s (%s%s)", r.label, strings.ToUpper(effort[:1]), effort[1:])
}

// modelArgs returns the model flags shared by the headless and interactive modes.
// Orchestrators reject --effort, so theirs goes in the per-session settings.
func modelArgs(p protocol.Profile) []string {
	model, effort := protocol.ResolveModelAndEffort(protocol.ProviderAntigravity, p.RequestedModel, p.Effort)
	type roles struct {
		Planner  string `json:"planner"`
		Executor string `json:"executor"`
	}
	settings := struct {
		Model        string `json:"model"`
		Orchestrator *roles `json:"orchestrator,omitempty"`
	}{Model: model}
	planner, composite := orchestratorPlanner(model)
	if composite {
		settings.Orchestrator = &roles{Planner: roleLabel(planner, effort), Executor: roleLabel(orchestratorExecutor, effort)}
	}
	b, _ := json.Marshal(settings) // strings only: cannot fail
	args := []string{"--settings", string(b), "--model", model}
	if effort != "" && !composite {
		args = append(args, "--effort", effort)
	}
	return args
}

func isArgonExecutorModel(lowerObs string) bool {
	for _, prefix := range []string{"gemini-helium", "gemini-4-hydrogen", "claude-sonnet", "gemini-flash-worker", "gemini-3.8-flash"} {
		if strings.HasPrefix(lowerObs, prefix) {
			return true
		}
	}
	return false
}

func agyModelAllowed(requestedModel, requestedEffort, stepModel string, priorModels []string) bool {
	model, effort := protocol.ResolveModelAndEffort(protocol.ProviderAntigravity, requestedModel, requestedEffort)
	req := strings.ToLower(model)
	obs := strings.ToLower(strings.TrimSpace(stepModel))
	if obs == "" {
		return true
	}
	if planner, ok := orchestratorPlanner(model); ok {
		// The planner always answers first; only then may the executor take over.
		return obs == planner.slug+"-"+effort ||
			(len(priorModels) > 0 && obs == orchestratorExecutor.slug+"-"+effort)
	}
	if strings.Contains(req, "orchestrator-g1-pro") {
		return strings.HasPrefix(obs, "gemini-4-argon") || (len(priorModels) > 0 && isArgonExecutorModel(obs))
	}
	return obs == req || strings.HasPrefix(obs, req+"-")
}

// verifyHeadlessModel applies R04 to a finished headless run. The stream only
// echoes the requested slug, so the models that really answered come from the
// transcript. Without them the observed model is "unknown", never the echo.
func verifyHeadlessModel(res *runtime.WorkerResult, p protocol.Profile, base, nonce string) error {
	requested, _ := protocol.ResolveModelAndEffort(protocol.ProviderAntigravity, p.RequestedModel, p.Effort)
	var observed []string
	for _, m := range strings.Split(res.ObservedModel, " -> ") {
		if m != "" && m != "unknown" && !strings.EqualFold(m, requested) {
			observed = append(observed, m)
		}
	}
	if found, steps := readTranscriptStepsGo(base, res.WorkerSessionID, nonce); found {
		if _, models := observedModelsFromSteps(steps); len(models) > 0 {
			observed = models
		}
	}
	res.ObservedModel = formatObservedModels(observed)
	if bad := findDisallowedModelList(p.RequestedModel, p.Effort, observed); bad != "" {
		msg := fmt.Sprintf("o Antigravity respondeu com o modelo %q, diferente do solicitado (%s); substituição silenciosa rejeitada (R04)", bad, describeRequest(p))
		res.Status, res.Summary = protocol.StatusFailed, msg
		return errors.New(msg)
	}
	return nil
}

// describeRequest names the resolved model and effort in R04 messages.
func describeRequest(p protocol.Profile) string {
	model, effort := protocol.ResolveModelAndEffort(protocol.ProviderAntigravity, p.RequestedModel, p.Effort)
	if effort == "" {
		return model
	}
	return model + ", esforço " + effort
}
