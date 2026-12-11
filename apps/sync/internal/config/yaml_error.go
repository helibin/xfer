package config

import (
	"fmt"
	"reflect"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Inspect schema fields instead of logging YAML decoder errors, which quote input values.
func yamlFieldError(n *yaml.Node, t reflect.Type, field string) error {
	if n.Kind == yaml.DocumentNode && len(n.Content) == 1 {
		return yamlFieldError(n.Content[0], t, field)
	}
	if n.Kind == yaml.AliasNode || n.Tag == "!!null" || n.Tag == "!!merge" {
		return invalid(field, fmt.Sprintf("aliases, merge keys and nulls are forbidden (line %d)", n.Line))
	}
	switch n.Tag {
	case "", "!!map", "!!seq", "!!str", "!!int", "!!bool":
	default:
		return invalid(field, fmt.Sprintf("unsupported YAML tag (line %d)", n.Line))
	}
	if t.Kind() == reflect.Struct && n.Kind == yaml.MappingNode {
		fields := map[string]reflect.Type{}
		var addFields func(reflect.Type)
		addFields = func(t reflect.Type) {
			for i := 0; i < t.NumField(); i++ {
				f := t.Field(i)
				name, options, _ := strings.Cut(f.Tag.Get("yaml"), ",")
				if options == "inline" {
					addFields(f.Type)
				} else {
					fields[name] = f.Type
				}
			}
		}
		addFields(t)
		seen := map[string]bool{}
		for i := 0; i < len(n.Content); i += 2 {
			key, value := n.Content[i], n.Content[i+1]
			if key.Tag != "!!str" {
				return invalid(field, fmt.Sprintf("configuration keys must be plain strings (line %d)", key.Line))
			}
			childType, ok := fields[key.Value]
			if !ok {
				return invalid(field, fmt.Sprintf("unknown configuration field (line %d)", key.Line))
			}
			child := key.Value
			if field != "" {
				child = field + "." + child
			}
			if seen[key.Value] {
				return invalid(child, fmt.Sprintf("duplicate configuration field (line %d)", key.Line))
			}
			seen[key.Value] = true
			if err := yamlFieldError(value, childType, child); err != nil {
				return err
			}
		}
	} else if t.Kind() == reflect.Slice && n.Kind == yaml.SequenceNode {
		for i, child := range n.Content {
			if err := yamlFieldError(child, t.Elem(), fmt.Sprintf("%s[%d]", field, i)); err != nil {
				return err
			}
		}
	} else if err := n.Decode(reflect.New(t).Interface()); err != nil {
		return invalid(field, fmt.Sprintf("invalid value type or format (line %d)", n.Line))
	}
	return nil
}
