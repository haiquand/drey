package procedure

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	outputPlaceholder = regexp.MustCompile(`\$\{STEPS\.([^.}]+)\.output\.([^}]+)\}`)
	statusPlaceholder = regexp.MustCompile(`\$\{STEPS\.([^.}]+)\.status\}`)
)

func resolveOutput(outputs map[string]map[string]any, stepID, field string) (any, error) {
	output, ok := outputs[stepID]
	if !ok {
		return nil, fmt.Errorf("%w: step %q has not produced output", ErrMissingOutput, stepID)
	}
	var current any = output
	for _, part := range strings.Split(field, ".") {
		mapping, ok := current.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: step %q output field %q is missing", ErrMissingOutput, stepID, field)
		}
		value, exists := mapping[part]
		if !exists {
			return nil, fmt.Errorf("%w: step %q output field %q is missing", ErrMissingOutput, stepID, field)
		}
		current = value
	}
	return current, nil
}

func interpolateString(value string, outputs map[string]map[string]any) (any, error) {
	matches := outputPlaceholder.FindAllStringSubmatchIndex(value, -1)
	if len(matches) == 0 {
		return value, nil
	}
	if len(matches) == 1 && matches[0][0] == 0 && matches[0][1] == len(value) {
		match := matches[0]
		return resolveOutput(outputs, value[match[2]:match[3]], value[match[4]:match[5]])
	}
	var builder strings.Builder
	last := 0
	for _, match := range matches {
		builder.WriteString(value[last:match[0]])
		resolved, err := resolveOutput(outputs, value[match[2]:match[3]], value[match[4]:match[5]])
		if err != nil {
			return nil, err
		}
		builder.WriteString(renderValue(resolved))
		last = match[1]
	}
	builder.WriteString(value[last:])
	return builder.String(), nil
}

func interpolateValue(value any, outputs map[string]map[string]any) (any, error) {
	switch typed := value.(type) {
	case string:
		return interpolateString(typed, outputs)
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			resolved, err := interpolateValue(item, outputs)
			if err != nil {
				return nil, err
			}
			out[key] = resolved
		}
		return out, nil
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			resolved, err := interpolateValue(item, outputs)
			if err != nil {
				return nil, err
			}
			out[i] = resolved
		}
		return out, nil
	default:
		return value, nil
	}
}

func interpolateParams(params map[string]any, outputs map[string]map[string]any) (map[string]any, error) {
	if params == nil {
		return nil, nil
	}
	resolved, err := interpolateValue(params, outputs)
	if err != nil {
		return nil, err
	}
	return resolved.(map[string]any), nil
}

func renderValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		return strconv.FormatBool(typed)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return fmt.Sprint(typed)
		}
		return string(encoded)
	}
}

type conditionContext struct {
	outputs  map[string]map[string]any
	statuses map[string]StepStatus
}

func evaluateCondition(expression string, context conditionContext) (bool, error) {
	expression = strings.TrimSpace(expression)
	if expression == "" || strings.EqualFold(expression, "true") {
		return true, nil
	}
	if strings.EqualFold(expression, "false") {
		return false, nil
	}

	// A condition made only of a placeholder resolves to its native value.
	if match := outputPlaceholder.FindStringSubmatch(expression); len(match) == 3 && match[0] == expression {
		value, err := resolveOutput(context.outputs, match[1], match[2])
		if err != nil {
			return false, err
		}
		return truthy(value), nil
	}
	if match := statusPlaceholder.FindStringSubmatch(expression); len(match) == 2 && match[0] == expression {
		status, ok := context.statuses[match[1]]
		if !ok {
			return false, fmt.Errorf("%w: step %q has no status", ErrInvalidCondition, match[1])
		}
		return truthy(string(status)), nil
	}

	for _, operator := range []string{" contains ", " != ", " == "} {
		index := strings.Index(expression, operator)
		if index < 0 {
			continue
		}
		left, err := resolveConditionOperand(expression[:index], context)
		if err != nil {
			return false, err
		}
		right, err := resolveConditionOperand(expression[index+len(operator):], context)
		if err != nil {
			return false, err
		}
		switch strings.TrimSpace(operator) {
		case "contains":
			return strings.Contains(renderValue(left), renderValue(right)), nil
		case "!=":
			return renderValue(left) != renderValue(right), nil
		case "==":
			return renderValue(left) == renderValue(right), nil
		}
	}
	return false, fmt.Errorf("%w: unsupported expression %q", ErrInvalidCondition, expression)
}

func resolveConditionOperand(operand string, context conditionContext) (any, error) {
	operand = strings.TrimSpace(operand)
	if match := outputPlaceholder.FindStringSubmatch(operand); len(match) == 3 && match[0] == operand {
		return resolveOutput(context.outputs, match[1], match[2])
	}
	if match := statusPlaceholder.FindStringSubmatch(operand); len(match) == 2 && match[0] == operand {
		status, ok := context.statuses[match[1]]
		if !ok {
			return nil, fmt.Errorf("%w: step %q has no status", ErrInvalidCondition, match[1])
		}
		return string(status), nil
	}
	if outputPlaceholder.MatchString(operand) || statusPlaceholder.MatchString(operand) {
		return interpolateConditionString(operand, context)
	}
	if len(operand) >= 2 {
		if (operand[0] == '"' && operand[len(operand)-1] == '"') ||
			(operand[0] == '\'' && operand[len(operand)-1] == '\'') {
			return operand[1 : len(operand)-1], nil
		}
	}
	return operand, nil
}

func interpolateConditionString(value string, context conditionContext) (string, error) {
	replaced := statusPlaceholder.ReplaceAllStringFunc(value, func(match string) string {
		parts := statusPlaceholder.FindStringSubmatch(match)
		if len(parts) != 2 {
			return match
		}
		status, ok := context.statuses[parts[1]]
		if !ok {
			return ""
		}
		return string(status)
	})
	resolved, err := interpolateString(replaced, context.outputs)
	if err != nil {
		return "", err
	}
	return renderValue(resolved), nil
}

func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		trimmed := strings.TrimSpace(typed)
		return trimmed != "" && !strings.EqualFold(trimmed, "false") &&
			trimmed != "0" && trimmed != "null" && trimmed != "[]" && trimmed != "{}"
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	case map[string]any:
		return len(typed) > 0
	case []any:
		return len(typed) > 0
	default:
		return true
	}
}
