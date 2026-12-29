package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

var (
	_ basetypes.StringTypable                    = automationRuleJSONType{}
	_ basetypes.StringValuableWithSemanticEquals = automationRuleJSON{}
)

// automationRuleJSONType is the type of an automation rule's JSON. A rule the
// server returns counts as equal to the configured one when it holds
// everything the configuration sets, so the fields the server adds, such as
// component IDs and defaults, do not show as changes.
type automationRuleJSONType struct {
	basetypes.StringType
}

func (t automationRuleJSONType) Equal(o attr.Type) bool {
	other, ok := o.(automationRuleJSONType)
	if !ok {
		return false
	}
	return t.StringType.Equal(other.StringType)
}

func (t automationRuleJSONType) String() string {
	return "automationRuleJSONType"
}

func (t automationRuleJSONType) ValueFromString(_ context.Context, in basetypes.StringValue) (basetypes.StringValuable, diag.Diagnostics) {
	return automationRuleJSON{StringValue: in}, nil
}

func (t automationRuleJSONType) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	attrValue, err := t.StringType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}

	stringValue, ok := attrValue.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected value type of %T", attrValue)
	}

	stringValuable, diags := t.ValueFromString(ctx, stringValue)
	if diags.HasError() {
		return nil, fmt.Errorf("unexpected error converting StringValue to StringValuable: %v", diags)
	}

	return stringValuable, nil
}

func (t automationRuleJSONType) ValueType(_ context.Context) attr.Value {
	return automationRuleJSON{}
}

// automationRuleJSON is an automation rule's JSON. See automationRuleJSONType.
type automationRuleJSON struct {
	basetypes.StringValue
}

func newAutomationRuleJSON(s string) automationRuleJSON {
	return automationRuleJSON{StringValue: basetypes.NewStringValue(s)}
}

func (v automationRuleJSON) Type(_ context.Context) attr.Type {
	return automationRuleJSONType{}
}

func (v automationRuleJSON) Equal(o attr.Value) bool {
	other, ok := o.(automationRuleJSON)
	if !ok {
		return false
	}
	return v.StringValue.Equal(other.StringValue)
}

// StringSemanticEquals reports whether v, a rule the server returned, holds
// everything in prior, the rule as configured, leaving out schemaVersion
// keys. The framework then keeps the configured JSON in state.
func (v automationRuleJSON) StringSemanticEquals(_ context.Context, prior basetypes.StringValuable) (bool, diag.Diagnostics) {
	var diags diag.Diagnostics

	priorValue, ok := prior.(automationRuleJSON)
	if !ok {
		diags.AddError(
			"Semantic Equality Check Error",
			fmt.Sprintf("Expected value type %T, got %T. Please report this to the provider developers.", v, prior),
		)
		return false, diags
	}

	want, err := decodeJSON(priorValue.ValueString())
	if err != nil {
		return false, diags
	}
	got, err := decodeJSON(v.ValueString())
	if err != nil {
		return false, diags
	}

	return automationRuleDifference(want, got) == "", diags
}

// decodeJSON decodes one JSON value, with its numbers as json.Number.
func decodeJSON(s string) (any, error) {
	var v any
	if err := unmarshalJSONNumbers([]byte(s), &v); err != nil {
		return nil, err
	}
	return v, nil
}

// unmarshalJSONNumbers decodes one JSON value into v as json.Unmarshal does,
// but keeps numbers as json.Number rather than float64, so a rule's integer
// above 2^53 keeps every digit when it is sent back or compared.
func unmarshalJSONNumbers(data []byte, v any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(v); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("invalid character after top-level value")
	}
	return nil
}

// sameJSONNumber reports whether two JSON numbers are equal: exactly when
// both are integers that fit in 64 bits, so 9007199254740993 differs from
// 9007199254740992, and otherwise as float64 values, so 5 equals 5.0.
func sameJSONNumber(a, b json.Number) bool {
	if a == b {
		return true
	}
	x, errX := a.Int64()
	y, errY := b.Int64()
	if errX == nil && errY == nil {
		return x == y
	}
	f, errF := a.Float64()
	g, errG := b.Float64()
	return errF == nil && errG == nil && f == g
}

// jsonDifference returns "" when got holds everything in want, or else the
// path of the first place it does not, such as "components[0].value".
//
// An object holds another when it has each of the other's keys with a value
// that holds the other's value. It may have more keys. A key that is missing
// or null matches an empty value: null, false, "", [] or {}. An array holds
// another of the same length whose elements, in order, it holds. Any other
// value must be equal.
func jsonDifference(want, got any, path string) string {
	if isEmptyJSON(want) && isEmptyJSON(got) {
		return ""
	}

	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return pathOrRoot(path)
		}
		for _, key := range sortedKeys(w) {
			if diff := jsonDifference(w[key], g[key], path+"."+key); diff != "" {
				return diff
			}
		}
		return ""

	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return pathOrRoot(path)
		}
		for i := range w {
			if diff := jsonDifference(w[i], g[i], path+"["+strconv.Itoa(i)+"]"); diff != "" {
				return diff
			}
		}
		return ""

	case json.Number:
		g, ok := got.(json.Number)
		if !ok || !sameJSONNumber(w, g) {
			return pathOrRoot(path)
		}
		return ""

	default:
		if !reflect.DeepEqual(want, got) {
			return pathOrRoot(path)
		}
		return ""
	}
}

// isEmptyJSON reports whether v is null, false, "", [] or {}.
func isEmptyJSON(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case bool:
		return !t
	case string:
		return t == ""
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	}
	return false
}

// pathOrRoot returns path without its leading dot, or "(root)" for the root.
func pathOrRoot(path string) string {
	if path == "" {
		return "(root)"
	}
	if path[0] == '.' {
		return path[1:]
	}
	return path
}
