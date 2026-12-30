package prompt

import "encoding/json"

// OutputText defines the character offsets shared by the model's observation
// and read_tool_output. Whitespace in a string is part of the result.
func OutputText(raw json.RawMessage) string {
	v := decoded(raw)
	if s, ok := v.(string); ok {
		return s
	}
	return prettyJSON(v)
}
