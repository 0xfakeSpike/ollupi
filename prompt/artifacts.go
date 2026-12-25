package prompt

import (
	"fmt"
	"slices"
	"strings"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/skill"
)

const SkillArtifact = "agent_skill"

const maxArtifactRunes = skill.MaxInstructionRunes

func (w Window) CheckArtifacts(artifacts []conversation.Artifact) error {
	if len(artifacts) == 0 {
		return nil
	}
	for _, artifact := range artifacts {
		if artifact.Name == "" || strings.TrimSpace(artifact.Content) == "" {
			return fmt.Errorf("context artifact requires a name and content")
		}
		if artifact.Kind != SkillArtifact {
			return fmt.Errorf("context artifact %s/%s has unsupported kind", artifact.Kind, artifact.Name)
		}
		if len([]rune(artifact.Content)) > maxArtifactRunes {
			return fmt.Errorf("context artifact %s/%s exceeds %d runes", artifact.Kind, artifact.Name, maxArtifactRunes)
		}
	}
	if need, budget := llm.EstimateTokens(renderArtifacts(artifacts)), w.artifactBudget(); need > budget {
		return fmt.Errorf("the tool's context artifacts need about %d tokens; model %s leaves %d for them", need, w.model, budget)
	}
	return nil
}

func renderArtifact(a conversation.Artifact) string {
	return fmt.Sprintf("--- %s: %s ---\n%s", a.Kind, a.Name, a.Content)
}

func renderArtifacts(artifacts []conversation.Artifact) string {
	parts := make([]string, 0, len(artifacts))
	for _, a := range artifacts {
		parts = append(parts, renderArtifact(a))
	}
	return strings.Join(parts, "\n\n")
}

// ActiveSkills uses the same checkpoint, reload and budget decisions as
// the transcript. A skill whose instructions were omitted must be reloaded.
func (w Window) ActiveSkills(items []conversation.Item) []string {
	var names []string
	for key, a := range newObservations(items, w.artifactBudget()).active {
		if key[0] == SkillArtifact && a.shown {
			names = append(names, key[1])
		}
	}
	slices.Sort(names)
	return names
}
