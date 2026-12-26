package trace

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

type field struct {
	name     string
	kind     reflect.Type
	optional bool
}

// shape rejects what encoding/json accepts silently: missing fields, repeated
// fields, nulls and names that differ only in case.
type shape struct {
	decoder *json.Decoder
	fields  map[reflect.Type][]field
}

func (s shape) check(name string, expected reflect.Type) error {
	token, err := s.decoder.Token()
	if err != nil {
		return err
	}
	switch expected.Kind() {
	case reflect.Struct:
		if token != json.Delim('{') {
			return fmt.Errorf("%s is not an object", name)
		}
		return s.checkObject(expected)
	case reflect.Slice:
		if token != json.Delim('[') {
			return fmt.Errorf("%s is not a list", name)
		}
		for s.decoder.More() {
			if err := s.check("an entry in "+name, expected.Elem()); err != nil {
				return err
			}
		}
		_, err := s.decoder.Token()
		return err
	default:
		if _, nested := token.(json.Delim); nested || token == nil {
			return fmt.Errorf("%s has no plain value", name)
		}
		return nil
	}
}

func (s shape) checkObject(expected reflect.Type) error {
	object := strings.ToLower(expected.Name())
	fields := s.fieldsOf(expected)
	seen := make([]bool, len(fields))
	for s.decoder.More() {
		token, err := s.decoder.Token()
		if err != nil {
			return err
		}
		position := -1
		for i := range fields {
			if token == fields[i].name {
				position = i
			}
		}
		if position < 0 {
			return fmt.Errorf("%s has an unknown field %.40q", object, token)
		}
		if seen[position] {
			return fmt.Errorf("%s repeats %s", object, token)
		}
		seen[position] = true
		if err := s.check(fields[position].name, fields[position].kind); err != nil {
			return err
		}
	}
	for i, field := range fields {
		if !seen[i] && !field.optional {
			return fmt.Errorf("%s has no %s", object, field.name)
		}
	}
	_, err := s.decoder.Token()
	return err
}

func (s shape) fieldsOf(object reflect.Type) []field {
	if fields, known := s.fields[object]; known {
		return fields
	}
	var fields []field
	for member := range object.Fields() {
		name, options, _ := strings.Cut(member.Tag.Get("json"), ",")
		fields = append(fields, field{name: name, kind: member.Type, optional: options == "omitempty"})
	}
	s.fields[object] = fields
	return fields
}
