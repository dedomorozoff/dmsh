package llm

import (
	"encoding/json"
	"fmt"
	"strings"
)

// localChatMessage — роль и текст для chat template llama.cpp.
type localChatMessage struct {
	Role    string
	Content string
}

// localToolInstructions объясняет локальной модели протокол вызова инструментов.
// JSON-контракт ответа при этом не меняется: без tool_call модель возвращает
// обычный ответ, который разбирается вызывающей стороной как раньше.
func localToolInstructions(specs []ToolSpec) string {
	if len(specs) == 0 {
		return ""
	}
	names := make([]string, 0, len(specs))
	for _, s := range specs {
		names = append(names, s.Name)
	}
	return "Tools available: " + strings.Join(names, ", ") + ". " +
		"To use one, reply ONLY with JSON: {\"tool_call\":{\"name\":\"tool_name\",\"arguments\":{...}}}. " +
		"Otherwise return the normal dmsh JSON answer."
}

// localChatMessages разворачивает историю диалога в role/content пары.
// Результат инструмента идёт пользовательской ролью с явной меткой: шаблоны
// большинства локальных моделей не знают роль tool.
func localChatMessages(req ChatRequest, instruction string) []localChatMessage {
	out := make([]localChatMessage, 0, len(req.Messages)+1)
	for _, m := range req.Messages {
		role, content := string(m.Role), m.Content
		switch m.Role {
		case RoleSystem:
			if instruction != "" {
				content = strings.TrimSpace(content + "\n" + instruction)
			}
		case RoleAssistant:
			if len(m.ToolCalls) > 0 {
				b, err := json.Marshal(map[string]any{"tool_calls": m.ToolCalls})
				if err == nil {
					content = strings.TrimSpace(content + "\n" + string(b))
				}
			}
		case RoleTool:
			role = string(RoleUser)
			name := strings.TrimSpace(m.Name)
			if name == "" {
				name = m.ToolCallID
			}
			label := ""
			if name != "" {
				label = " " + name
			}
			content = fmt.Sprintf("[tool result%s] %s", label, content)
		}
		out = append(out, localChatMessage{Role: role, Content: content})
	}
	if len(out) == 0 && instruction != "" {
		out = append(out, localChatMessage{Role: string(RoleUser), Content: instruction})
	}
	return out
}

type localToolEnvelope struct {
	ToolCall  *localToolCall  `json:"tool_call"`
	ToolCalls []localToolCall `json:"tool_calls"`
}

type localToolCall struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// parseLocalToolOutput извлекает вызовы инструментов из ответа модели.
// Пустой срез без ошибки означает обычный JSON-ответ dmsh.
func parseLocalToolOutput(raw string) ([]ToolCall, error) {
	obj := firstJSONObject(raw)
	if obj == "" {
		return nil, fmt.Errorf("llm: no JSON object in local model output")
	}
	var env localToolEnvelope
	if err := json.Unmarshal([]byte(obj), &env); err != nil {
		return nil, fmt.Errorf("llm: invalid local tool output: %w", err)
	}
	calls := make([]ToolCall, 0, len(env.ToolCalls)+1)
	if env.ToolCall != nil {
		env.ToolCalls = append([]localToolCall{*env.ToolCall}, env.ToolCalls...)
	}
	for i, c := range env.ToolCalls {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			continue
		}
		args := strings.TrimSpace(string(c.Arguments))
		if args == "" {
			args = "{}"
		}
		calls = append(calls, ToolCall{
			ID:        fmt.Sprintf("local-%d", i),
			Type:      "function",
			Name:      name,
			Arguments: args,
		})
	}
	return calls, nil
}

// firstJSONObject возвращает первый сбалансированный JSON-объект из строки
// модели (возможны префиксы и markdown-обёртки).
func firstJSONObject(s string) string {
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return ""
	}
	s = s[start:]
	depth, inString, escaped := 0, false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[:i+1]
			}
		}
	}
	return ""
}

// localJSONGrammar — GBNF из llama.cpp/grammars/json.gbnf: локальная модель
// обязана выдавать валидный JSON, а парсер и так умеет repair.
func localJSONGrammar() string {
	return `root ::= object
value ::= object | array | string | number | ("true" | "false" | "null") ws
object ::= "{" ws (string ":" ws value ("," ws string ":" ws value)*)? "}" ws
array ::= "[" ws (value ("," ws value)*)? "]" ws
string ::= "\"" ([^"\\\x7F\x00-\x1F] | "\\" (["\\bfnrt] | "u" [0-9a-fA-F]{4}))* "\"" ws
number ::= ("-"? ([0-9] | [1-9] [0-9]{0,15})) ("." [0-9]+)? ([eE] [-+]? [0-9] [1-9]{0,15})? ws
ws ::= | " " | "\n" [ \t]{0,20}
`
}
