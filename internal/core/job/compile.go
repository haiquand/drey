package job

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Compile normalises, validates and deterministically topologically sorts a
// job definition. It accepts either Compile(definition) with inferred mode
// or Compile(mode, definition). The definition may be a Definition, *Definition,
// json.RawMessage, []byte, JSON string or a JSON-compatible map/slice.
func Compile(args ...any) (*Plan, error) {
	mode, definition, err := compileArguments(args)
	if err != nil {
		return nil, err
	}
	def, err := normalizeDefinition(definition)
	if err != nil {
		return nil, err
	}
	if mode == "" {
		switch {
		case len(def.Steps) > 0:
			mode = ModeGraph
		case len(def.Stages) > 0:
			mode = ModeStages
		default:
			return nil, fmt.Errorf("%w: definition has neither steps nor stages", ErrInvalidDefinition)
		}
	}
	if !mode.valid() {
		return nil, fmt.Errorf("%w: mode %q must be %q or %q",
			ErrInvalidDefinition, string(mode), ModeGraph, ModeStages)
	}

	var nodes []*Node
	switch mode {
	case ModeGraph:
		if len(def.Steps) == 0 {
			return nil, fmt.Errorf("%w: graph has no steps", ErrInvalidDefinition)
		}
		nodes = make([]*Node, 0, len(def.Steps))
		for i, step := range def.Steps {
			nodes = append(nodes, &Node{Step: step, Depends: step.Depends, Stage: -1, Index: i})
		}
	case ModeStages:
		if len(def.Stages) == 0 {
			return nil, fmt.Errorf("%w: stages mode has no stages", ErrInvalidDefinition)
		}
		index := 0
		previous := []string{}
		for stageIndex, stage := range def.Stages {
			current := make([]string, 0, len(stage.Steps))
			for _, step := range stage.Steps {
				depends := make([]string, 0, len(previous)+len(step.Depends))
				depends = append(depends, previous...)
				depends = append(depends, step.Depends...)
				nodes = append(nodes, &Node{Step: step, Depends: depends, Stage: stageIndex, Index: index})
				index++
				current = append(current, step.ID)
			}
			previous = append(previous, current...)
		}
	}

	if len(nodes) == 0 {
		return nil, fmt.Errorf("%w: job has no steps", ErrInvalidDefinition)
	}
	plan, err := validateAndOrder(mode, nodes)
	if err != nil {
		return nil, err
	}
	return plan, nil
}

// CompileDefinition is a typed convenience wrapper around Compile.
func CompileDefinition(mode Mode, definition Definition) (*Plan, error) {
	return Compile(mode, definition)
}

// Validate compiles the definition and discards the resulting plan. Like
// Compile it accepts Validate(definition) or Validate(mode, definition).
func Validate(args ...any) error {
	_, err := Compile(args...)
	return err
}

func compileArguments(args []any) (Mode, any, error) {
	switch len(args) {
	case 1:
		return "", args[0], nil
	case 2:
		if mode, ok := modeArgument(args[0]); ok {
			return mode, args[1], nil
		}
		if mode, ok := modeArgument(args[1]); ok {
			return mode, args[0], nil
		}
		return "", nil, fmt.Errorf("%w: expected a mode argument", ErrInvalidDefinition)
	default:
		return "", nil, fmt.Errorf("%w: expected a definition and optional mode", ErrInvalidDefinition)
	}
}

func modeArgument(value any) (Mode, bool) {
	switch typed := value.(type) {
	case Mode:
		return typed, true
	case string:
		trimmed := strings.TrimSpace(typed)
		if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
			mode := Mode(trimmed)
			if mode == ModeGraph || mode == ModeStages || trimmed == "" {
				return mode, true
			}
		}
	}
	return "", false
}

// ValidateDefinition is a typed convenience wrapper around Validate.
func ValidateDefinition(mode Mode, definition Definition) error {
	return Validate(mode, definition)
}

// Validate re-runs the graph checks over an already compiled plan.
func (p *Plan) Validate() error {
	if p == nil {
		return fmt.Errorf("%w: plan is nil", ErrInvalidDefinition)
	}
	nodes := make([]*Node, len(p.Nodes))
	copy(nodes, p.Nodes)
	_, err := validateAndOrder(p.Mode, nodes)
	return err
}

func normalizeDefinition(definition any) (Definition, error) {
	var def Definition
	switch value := definition.(type) {
	case Definition:
		return value, nil
	case *Definition:
		if value == nil {
			return def, fmt.Errorf("%w: definition is nil", ErrInvalidDefinition)
		}
		return *value, nil
	case json.RawMessage:
		return decodeDefinition(value)
	case []byte:
		return decodeDefinition(value)
	case string:
		return decodeDefinition([]byte(value))
	case nil:
		return def, fmt.Errorf("%w: definition is nil", ErrInvalidDefinition)
	default:
		raw, err := json.Marshal(value)
		if err != nil {
			return def, fmt.Errorf("%w: encode definition: %v", ErrInvalidDefinition, err)
		}
		return decodeDefinition(raw)
	}
}

// ParseDefinition decodes a JSON job definition without compiling it.
func ParseDefinition(raw []byte) (Definition, error) {
	return decodeDefinition(raw)
}

func decodeDefinition(raw []byte) (Definition, error) {
	var def Definition
	if err := json.Unmarshal(raw, &def); err != nil {
		return def, fmt.Errorf("%w: decode definition: %v", ErrInvalidDefinition, err)
	}
	return def, nil
}

func validateAndOrder(mode Mode, nodes []*Node) (*Plan, error) {
	index := make(map[string]*Node, len(nodes))
	ids := make([]string, 0, len(nodes))
	for position, node := range nodes {
		if node == nil {
			return nil, fmt.Errorf("%w: step %d is nil", ErrInvalidDefinition, position)
		}
		node.Step.ID = strings.TrimSpace(node.Step.ID)
		node.Step.Action = Action(strings.TrimSpace(string(node.Step.Action)))
		if node.Step.ID == "" {
			return nil, fmt.Errorf("%w: step %d has an empty id", ErrInvalidDefinition, position)
		}
		if _, duplicate := index[node.Step.ID]; duplicate {
			return nil, fmt.Errorf("%w: %q", ErrDuplicateStep, node.Step.ID)
		}
		if err := validateStep(node.Step); err != nil {
			return nil, err
		}
		node.Index = position
		for _, dependency := range node.Depends {
			if strings.TrimSpace(dependency) == "" {
				return nil, fmt.Errorf("%w: step %q has an empty dependency", ErrInvalidDefinition, node.Step.ID)
			}
		}
		node.Depends = uniqueTrimmed(node.Depends)
		index[node.Step.ID] = node
		ids = append(ids, node.Step.ID)
	}

	dependents := make(map[string][]string, len(nodes))
	indegree := make(map[string]int, len(nodes))
	for _, node := range nodes {
		for _, dependency := range node.Depends {
			if dependency == "" {
				return nil, fmt.Errorf("%w: step %q has an empty dependency", ErrInvalidDefinition, node.Step.ID)
			}
			if dependency == node.Step.ID {
				return nil, fmt.Errorf("%w: step %q depends on itself", ErrCycle, node.Step.ID)
			}
			if _, exists := index[dependency]; !exists {
				return nil, fmt.Errorf("%w: step %q depends on %q", ErrMissingDependency, node.Step.ID, dependency)
			}
			indegree[node.Step.ID]++
			dependents[dependency] = append(dependents[dependency], node.Step.ID)
		}
	}

	processed := make(map[string]bool, len(nodes))
	order := make([]string, 0, len(nodes))
	for len(order) < len(nodes) {
		next := -1
		for i, node := range nodes {
			if !processed[node.Step.ID] && indegree[node.Step.ID] == 0 {
				next = i
				break
			}
		}
		if next < 0 {
			cycle := make([]string, 0, len(nodes)-len(order))
			for _, node := range nodes {
				if !processed[node.Step.ID] {
					cycle = append(cycle, node.Step.ID)
				}
			}
			sort.Strings(cycle)
			return nil, fmt.Errorf("%w involving steps %s", ErrCycle, strings.Join(cycle, ", "))
		}
		id := nodes[next].Step.ID
		processed[id] = true
		order = append(order, id)
		for _, dependent := range dependents[id] {
			indegree[dependent]--
		}
	}

	return &Plan{Mode: mode, Nodes: nodes, Order: order, index: index}, nil
}

func validateStep(step Step) error {
	if !step.Action.valid() {
		return fmt.Errorf("%w: step %q action %q must be plan, backup, check, forget, approval, http or copy",
			ErrInvalidAction, step.ID, string(step.Action))
	}
	if step.Action == ActionHTTP {
		if err := (HTTPActionSpec{}).ValidateParams(step.Params); err != nil {
			return fmt.Errorf("step %q: %w", step.ID, err)
		}
	}
	if step.Action == ActionCopy {
		if err := (CopyActionSpec{}).ValidateParams(step.Params); err != nil {
			return fmt.Errorf("step %q: %w", step.ID, err)
		}
	}
	if step.Timeout < 0 || step.TimeoutSec < 0 {
		return fmt.Errorf("%w: step %q timeout must not be negative", ErrInvalidTimeout, step.ID)
	}
	if step.ApprovalTimeout < 0 || step.ApprovalTimeoutSec < 0 {
		return fmt.Errorf("%w: step %q approval timeout must not be negative", ErrInvalidTimeout, step.ID)
	}
	if err := validRetryPolicy(step.RetryPolicy); err != nil {
		return fmt.Errorf("step %q: %w", step.ID, err)
	}
	for _, condition := range step.ContinueOn {
		if _, ok := NormalizeContinueCondition(string(condition)); !ok {
			return fmt.Errorf("%w: step %q has %q", ErrInvalidContinueOn, step.ID, string(condition))
		}
	}
	return nil
}

func uniqueTrimmed(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if _, duplicate := seen[trimmed]; duplicate {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}
