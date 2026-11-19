// Package schema validates simulator events and command replies against the AsyncAPI contract
// (SIM-26). Payload schemas live in openapi.yaml; asyncapi.yaml points at them.
package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
)

const openAPIURL = "file:///contracts/openapi.yaml"

// Validator checks raw JSON payloads against the compiled contract schemas.
type Validator struct {
	schemas map[string]*jsonschema.Schema
}

// Load reads asyncapi.yaml and openapi.yaml from contractsDir and compiles every schema that an
// AsyncAPI message payload references.
func Load(contractsDir string) (*Validator, error) {
	asyncDoc, err := readYAML(filepath.Join(contractsDir, "asyncapi.yaml"))
	if err != nil {
		return nil, err
	}
	openDoc, err := readYAML(filepath.Join(contractsDir, "openapi.yaml"))
	if err != nil {
		return nil, err
	}
	openJSON, err := json.Marshal(openDoc)
	if err != nil {
		return nil, fmt.Errorf("schema: encode openapi.yaml: %w", err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(openJSON))
	if err != nil {
		return nil, fmt.Errorf("schema: parse openapi.yaml: %w", err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	if err := c.AddResource(openAPIURL, inst); err != nil {
		return nil, fmt.Errorf("schema: add openapi.yaml: %w", err)
	}

	names, err := payloadSchemaNames(asyncDoc)
	if err != nil {
		return nil, err
	}
	v := &Validator{schemas: map[string]*jsonschema.Schema{}}
	for _, name := range names {
		s, err := c.Compile(openAPIURL + "#/components/schemas/" + name)
		if err != nil {
			return nil, fmt.Errorf("schema: compile %s: %w", name, err)
		}
		v.schemas[name] = s
	}
	for _, need := range []string{"Snapshot", "Delta", "CommandAck", "CommandReject"} {
		if v.schemas[need] == nil {
			return nil, fmt.Errorf("schema: asyncapi.yaml has no message payload referencing %s", need)
		}
	}
	return v, nil
}

func payloadSchemaNames(doc map[string]any) ([]string, error) {
	msgs, _ := dig(doc, "components", "messages").(map[string]any)
	if len(msgs) == 0 {
		return nil, errors.New("schema: asyncapi.yaml has no components.messages")
	}
	seen := map[string]bool{}
	var names []string
	for key, m := range msgs {
		ref, _ := dig(m, "payload", "schema", "$ref").(string)
		if ref == "" {
			continue
		}
		i := strings.LastIndex(ref, "#/components/schemas/")
		if i < 0 || path.Base(strings.TrimSuffix(ref[:i], "/")) != "openapi.yaml" && ref[:i] != "" {
			return nil, fmt.Errorf("schema: message %s: unsupported payload $ref %q", key, ref)
		}
		name := ref[i+len("#/components/schemas/"):]
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names, nil
}

func dig(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

func readYAML(file string) (map[string]any, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("schema: read %s: %w", file, err)
	}
	var doc any
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("schema: parse %s: %w", file, err)
	}
	m, ok := normalize(doc).(map[string]any)
	if !ok {
		return nil, fmt.Errorf("schema: %s is not a mapping", file)
	}
	return m, nil
}

// normalize makes a decoded YAML tree JSON-encodable.
func normalize(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = normalize(e)
		}
		return x
	case map[any]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			m[fmt.Sprint(k)] = normalize(e)
		}
		return m
	case []any:
		for i, e := range x {
			x[i] = normalize(e)
		}
		return x
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	}
	return v
}

// Event validates a snapshot or delta, chosen by its `type` field.
func (v *Validator) Event(raw []byte) error {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return fmt.Errorf("event is not a JSON object: %w", err)
	}
	switch head.Type {
	case "snapshot":
		return v.Validate("Snapshot", raw)
	case "delta":
		return v.Validate("Delta", raw)
	}
	return fmt.Errorf("event type %q is not snapshot or delta", head.Type)
}

// Reply validates a command reply, chosen by its `status` field.
func (v *Validator) Reply(raw []byte) error {
	var head struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return fmt.Errorf("reply is not a JSON object: %w", err)
	}
	switch head.Status {
	case "ack":
		return v.Validate("CommandAck", raw)
	case "reject":
		return v.Validate("CommandReject", raw)
	}
	return fmt.Errorf("reply status %q is not ack or reject", head.Status)
}

// Validate checks raw against the named schema of openapi.yaml referenced from asyncapi.yaml.
func (v *Validator) Validate(name string, raw []byte) error {
	s, ok := v.schemas[name]
	if !ok {
		return fmt.Errorf("schema %q is not referenced by any AsyncAPI message", name)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	if err := s.Validate(inst); err != nil {
		return fmt.Errorf("%s: %v", name, err)
	}
	return nil
}
