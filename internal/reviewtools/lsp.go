package reviewtools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

var (
	ErrNavigationUnsupported = errors.New("language server does not provide this action")
	ErrNavigationLocation    = errors.New("location is outside the review snapshot")
	ErrNavigationRejected    = errors.New("language server could not answer for this selection")
	ErrNavigationContext     = errors.New("some source was omitted from navigation context")
)

type NavigationRequest struct {
	Path    string `json:"path"`
	Side    string `json:"side"`
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Action  string `json:"action"`
	NewName string `json:"newName,omitempty"`
}

type NavigationResult struct {
	Actions []string        `json:"actions"`
	Result  json.RawMessage `json:"result"`
}

type lspAction struct {
	name       string
	capability string
	method     string
}

var lspActions = []lspAction{
	{"definition", "definitionProvider", "textDocument/definition"},
	{"references", "referencesProvider", "textDocument/references"},
	{"hover", "hoverProvider", "textDocument/hover"},
	{"implementation", "implementationProvider", "textDocument/implementation"},
	{"typeDefinition", "typeDefinitionProvider", "textDocument/typeDefinition"},
	{"documentSymbol", "documentSymbolProvider", "textDocument/documentSymbol"},
	{"codeAction", "codeActionProvider", "textDocument/codeAction"},
	{"rename", "renameProvider", "textDocument/rename"},
}

// Navigate runs a read-only LSP request against one side of the frozen tree.
// Line and column are one-based UTF-16 positions, like the browser selection.
func Navigate(parent context.Context, snapshot *Snapshot, profiles []LSPProfile, request NavigationRequest) (result NavigationResult, returnErr error) {
	empty := NavigationResult{Actions: []string{}}
	if !sourcePath(request.Path) {
		return empty, errors.New("invalid navigation path")
	}
	if err := ValidateProfiles(nil, profiles); err != nil {
		return empty, err
	}
	profile := matchingServer(profiles, request.Path)
	if profile == nil {
		if request.Action == "capabilities" {
			return empty, nil
		}
		return empty, errors.New("no language-server profile matches this file")
	}
	if snapshot == nil {
		return empty, errors.New("navigation requires a frozen snapshot")
	}
	tree, err := snapshot.tree(request.Side)
	if err != nil {
		return empty, err
	}
	source, err := snapshot.ReadFile(request.Side, request.Path)
	if err != nil {
		return empty, errors.New("navigation file is unavailable on this revision")
	}
	if !utf8.Valid(source) {
		return empty, errors.New("navigation file is not UTF-8 source")
	}
	atSymbol := request.Action == "capabilities" && (request.Line != 0 || request.Column != 0)
	positionRequest := request
	if atSymbol {
		positionRequest.Action = "codeAction"
	}
	params, err := navigationParams(positionRequest, tree, string(source))
	if err != nil {
		return empty, err
	}

	ctx, cancel := boundedContext(parent, profile.TimeoutSeconds)
	defer cancel()
	defer func() {
		if returnErr != nil && ctx.Err() != nil {
			returnErr = ctx.Err()
		}
	}()
	root := projectRoot(tree, request.Path, profile.RootMarkers)
	client, closeServer, err := openLanguageServer(ctx, tree, root, *profile)
	if err != nil {
		return empty, err
	}
	defer closeServer()

	available, err := client.initialize()
	if err != nil {
		return empty, err
	}
	var action lspAction
	for _, candidate := range lspActions {
		if available[candidate.capability] {
			empty.Actions = append(empty.Actions, candidate.name)
			if request.Action == candidate.name {
				action = candidate
			}
		}
	}
	if request.Action == "capabilities" && (!atSymbol || !available["codeActionProvider"]) {
		return empty, nil
	}
	if !atSymbol && action.method == "" {
		if request.Action == "codeAction" && request.Column == 0 {
			return empty, nil
		}
		return empty, ErrNavigationUnsupported
	}
	document := map[string]any{
		"uri":        sourceURI(filepath.Join(tree, filepath.FromSlash(request.Path))),
		"languageId": profile.LanguageID,
		"version":    1,
		"text":       string(source),
	}
	if err := client.notify("textDocument/didOpen", map[string]any{"textDocument": document}); err != nil {
		return empty, err
	}
	if atSymbol {
		// An advertised provider can still have no fix at this position.
		raw, err := client.call("textDocument/codeAction", params)
		if err != nil || !hasEnabledCodeAction(raw) {
			empty.Actions = slices.DeleteFunc(empty.Actions, func(method string) bool { return method == "codeAction" })
		}
		return empty, nil
	}
	response, err := client.call(action.method, params)
	if err != nil {
		return empty, err
	}
	if action.name == "codeAction" && client.resolveCodeActions {
		response, err = client.resolveActions(response)
		if err != nil {
			return empty, err
		}
	}
	empty.Result, err = sanitizeNavigation(tree, response)
	if request.Action != "documentSymbol" && request.Action != "codeAction" &&
		(errors.Is(err, ErrNavigationLocation) || err == nil && emptyNavigationResult(empty.Result)) {
		if _, limitErr := os.Stat(filepath.Join(snapshot.directory, incompleteNavigation)); limitErr == nil {
			return empty, ErrNavigationContext
		}
	}
	return empty, err
}

func emptyNavigationResult(result json.RawMessage) bool {
	value := bytes.TrimSpace(result)
	return len(value) == 0 || bytes.Equal(value, []byte("null")) || bytes.Equal(value, []byte("[]"))
}

func hasEnabledCodeAction(raw json.RawMessage) bool {
	type codeAction struct {
		Title    string
		Disabled *json.RawMessage
	}
	var actions []codeAction
	return json.Unmarshal(raw, &actions) == nil && slices.ContainsFunc(actions, func(action codeAction) bool {
		return action.Title != "" && action.Disabled == nil
	})
}

// HasLanguageServer checks profile coverage without starting a process.
func HasLanguageServer(profiles []LSPProfile, file string) bool {
	return sourcePath(file) && matchingServer(profiles, file) != nil
}

func matchingServer(profiles []LSPProfile, file string) *LSPProfile {
	for _, profile := range profiles {
		if !profile.Disabled && matches(profile.Files, file) {
			return &profile
		}
	}
	return nil
}

func navigationParams(request NavigationRequest, tree, source string) (map[string]any, error) {
	params := map[string]any{
		"textDocument": map[string]string{"uri": sourceURI(filepath.Join(tree, filepath.FromSlash(request.Path)))},
	}
	if request.Action == "capabilities" || request.Action == "documentSymbol" {
		return params, nil
	}
	line, column := request.Line-1, request.Column-1
	if request.Action == "codeAction" && request.Column == 0 {
		column = 0
	}
	text, found := navigationLine(source, line)
	if !found || !validColumn(text, column) {
		return nil, errors.New("navigation position is outside the selected file")
	}
	position := map[string]int{"line": line, "character": column}
	switch request.Action {
	case "codeAction":
		end := position
		if request.Column == 0 {
			length := 0
			for _, r := range text {
				length += utf16.RuneLen(r)
			}
			end = map[string]int{"line": line, "character": length}
		}
		params["range"] = map[string]any{"start": position, "end": end}
		params["context"] = map[string]any{"diagnostics": []any{}}
	case "rename":
		if request.NewName == "" || len(request.NewName) > 256 || strings.IndexFunc(request.NewName, unicode.IsControl) >= 0 {
			return nil, errors.New("rename preview requires a valid new name")
		}
		params["position"], params["newName"] = position, request.NewName
	default:
		params["position"] = position
		if request.Action == "references" {
			params["context"] = map[string]bool{"includeDeclaration": true}
		}
	}
	return params, nil
}

func navigationLine(source string, line int) (string, bool) {
	for text := range strings.SplitSeq(source, "\n") {
		if line == 0 {
			return strings.TrimSuffix(text, "\r"), true
		}
		line--
	}
	return "", false
}

func validColumn(text string, column int) bool {
	for _, r := range text {
		if column <= 0 {
			break
		}
		column -= utf16.RuneLen(r)
	}
	return column == 0
}

func sourceURI(name string) string {
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(name)}).String()
}

type lspClient struct {
	input              io.Writer
	output             *bufio.Reader
	id                 uint64
	root               string
	profile            LSPProfile
	resolveCodeActions bool
}

func openLanguageServer(ctx context.Context, tree, root string, profile LSPProfile) (*lspClient, func(), error) {
	command, cleanup, err := isolatedCommand(ctx, tree, root, profile.Command, profile.RuntimePaths, profile.GoModuleCache)
	if err != nil {
		return nil, nil, err
	}
	input, err := command.StdinPipe()
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	output, err := command.StdoutPipe()
	if err != nil {
		_ = input.Close()
		cleanup()
		return nil, nil, err
	}
	if err := command.Start(); err != nil {
		_ = input.Close()
		_ = output.Close()
		cleanup()
		return nil, nil, errors.New("could not start isolated language server")
	}
	closeServer := func() {
		_ = input.Close()
		_ = command.Cancel()
		_ = command.Wait()
		cleanup()
	}
	return &lspClient{input: input, output: bufio.NewReader(output), root: root, profile: profile}, closeServer, nil
}

func (c *lspClient) initialize() (map[string]bool, error) {
	params := map[string]any{
		"processId":             nil,
		"rootUri":               sourceURI(c.root),
		"rootPath":              c.root,
		"workspaceFolders":      c.folders(),
		"initializationOptions": c.profile.InitializationOptions,
		"capabilities": map[string]any{
			"general":   map[string]any{"positionEncodings": []string{"utf-16"}},
			"workspace": map[string]bool{"configuration": true, "workspaceFolders": true},
			"textDocument": map[string]any{
				"documentSymbol": map[string]bool{"hierarchicalDocumentSymbolSupport": true},
				"hover":          map[string]any{"contentFormat": []string{"plaintext", "markdown"}},
				"codeAction": map[string]any{
					"codeActionLiteralSupport": map[string]any{"codeActionKind": map[string]any{
						"valueSet": []string{"", "quickfix", "refactor", "source"},
					}},
					"dataSupport":    true,
					"resolveSupport": map[string]any{"properties": []string{"edit"}},
				},
			},
		},
	}
	raw, err := c.call("initialize", params)
	if err != nil {
		return nil, err
	}
	var result struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || result.Capabilities == nil {
		return nil, errors.New("language server returned invalid capabilities")
	}
	if raw := result.Capabilities["positionEncoding"]; len(raw) > 0 && !bytes.Equal(raw, []byte("\"utf-16\"")) {
		return nil, errors.New("language server did not negotiate UTF-16 positions")
	}
	capabilities := make(map[string]bool, len(lspActions))
	for _, action := range lspActions {
		raw := bytes.TrimSpace(result.Capabilities[action.capability])
		capabilities[action.capability] = bytes.Equal(raw, []byte("true")) || (len(raw) > 0 && raw[0] == '{')
	}
	var codeAction struct{ ResolveProvider bool }
	if json.Unmarshal(result.Capabilities["codeActionProvider"], &codeAction) == nil {
		c.resolveCodeActions = codeAction.ResolveProvider
	}
	if err := c.notify("initialized", struct{}{}); err != nil {
		return nil, err
	}
	if c.profile.Settings != nil {
		if err := c.notify("workspace/didChangeConfiguration", map[string]any{"settings": c.profile.Settings}); err != nil {
			return nil, err
		}
	}
	return capabilities, nil
}

func (c *lspClient) resolveActions(response json.RawMessage) (json.RawMessage, error) {
	var actions []json.RawMessage
	if err := json.Unmarshal(response, &actions); err != nil || len(actions) > 128 {
		return nil, errors.New("invalid or oversized code action list")
	}
	resolved := 0
	for index, action := range actions {
		var candidate struct{ Data, Edit json.RawMessage }
		if err := json.Unmarshal(action, &candidate); err != nil {
			return nil, errors.New("invalid code action")
		}
		if len(candidate.Data) == 0 || len(candidate.Edit) != 0 {
			continue
		}
		if resolved == 16 {
			break
		}
		resolved++
		preview, err := c.call("codeAction/resolve", action)
		if err == nil {
			actions[index] = preview
		}
	}
	return json.Marshal(actions)
}

func (c *lspClient) folders() []map[string]string {
	return []map[string]string{{"uri": sourceURI(c.root), "name": filepath.Base(c.root)}}
}

type rpcMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

func (c *lspClient) call(method string, params any) (json.RawMessage, error) {
	c.id++
	id := strconv.FormatUint(c.id, 10)
	if err := c.send(map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	for range 128 {
		message, err := readMessage(c.output)
		if err != nil {
			return nil, err
		}
		if message.Method != "" {
			if len(message.ID) > 0 {
				if err := c.answer(message); err != nil {
					return nil, err
				}
			}
			continue
		}
		if string(message.ID) != id {
			continue
		}
		if len(message.Error) > 0 && string(message.Error) != "null" {
			return nil, ErrNavigationRejected
		}
		if len(message.Result) == 0 {
			return nil, errors.New("language server response omitted its result")
		}
		return message.Result, nil
	}
	return nil, errors.New("language server exceeded the message limit")
}

func (c *lspClient) answer(message rpcMessage) error {
	response := map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": nil}
	switch message.Method {
	case "workspace/configuration":
		var query struct{ Items []struct{ Section string } }
		if err := json.Unmarshal(message.Params, &query); err != nil || len(query.Items) > 128 {
			return errors.New("invalid language server configuration request")
		}
		values := make([]any, 0, len(query.Items))
		for _, item := range query.Items {
			if item.Section == "" {
				values = append(values, c.profile.Settings)
			} else if value, ok := c.profile.Settings[item.Section]; ok {
				values = append(values, value)
			} else {
				values = append(values, field(c.profile.Settings, item.Section))
			}
		}
		response["result"] = values
	case "workspace/workspaceFolders":
		response["result"] = c.folders()
	case "workspace/applyEdit":
		response["result"] = map[string]bool{"applied": false}
	case "window/workDoneProgress/create", "window/showMessageRequest":
	default:
		delete(response, "result")
		response["error"] = map[string]any{"code": -32601, "message": "Unsupported request"}
	}
	return c.send(response)
}

func (c *lspClient) notify(method string, params any) error {
	return c.send(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (c *lspClient) send(value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(c.input, "Content-Length: %d\r\n\r\n", len(data)); err != nil {
		return errors.New("could not write language server message")
	}
	if _, err := c.input.Write(data); err != nil {
		return errors.New("could not write language server message")
	}
	return nil
}

func readMessage(reader *bufio.Reader) (rpcMessage, error) {
	length, seen := 0, false
	for headers := 0; ; headers++ {
		line, err := reader.ReadSlice('\n')
		if err != nil || headers > 16 {
			return rpcMessage{}, errors.New("invalid or interrupted language server frame")
		}
		header := strings.TrimRight(string(line), "\r\n")
		if header == "" {
			break
		}
		name, value, ok := strings.Cut(header, ":")
		if ok && strings.EqualFold(name, "Content-Length") {
			length, err = strconv.Atoi(strings.TrimSpace(value))
			if err != nil || seen || length < 1 || length > toolOutputLimit {
				return rpcMessage{}, errors.New("invalid language server frame size")
			}
			seen = true
		}
	}
	if !seen {
		return rpcMessage{}, errors.New("missing language server frame size")
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(reader, body); err != nil {
		return rpcMessage{}, errors.New("interrupted language server payload")
	}
	var message rpcMessage
	if err := json.Unmarshal(body, &message); err != nil {
		return rpcMessage{}, errors.New("invalid language server payload")
	}
	return message, nil
}

func sanitizeNavigation(tree string, raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) > toolOutputLimit {
		return nil, errors.New("language server result exceeds the output limit")
	}
	var result any
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, errors.New("language server response is not valid JSON")
	}
	if err := filterLocations(tree, result, 0); err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

func filterLocations(tree string, value any, depth int) error {
	if depth > 48 {
		return errors.New("language server response is too deeply nested")
	}
	switch item := value.(type) {
	case map[string]any:
		delete(item, "command")
		delete(item, "data")
		for key, child := range item {
			switch key {
			case "uri", "targetUri", "oldUri", "newUri":
				uri, ok := child.(string)
				if !ok || !strings.HasPrefix(uri, "file://") {
					return errors.New("language server returned a non-file location")
				}
				file, err := toolPath(tree, tree, uri)
				if err != nil {
					return ErrNavigationLocation
				}
				item[key] = file
			case "changes":
				changes, ok := child.(map[string]any)
				if !ok {
					return errors.New("invalid workspace edit")
				}
				paths := make(map[string]any, len(changes))
				for uri, edits := range changes {
					file, err := toolPath(tree, tree, uri)
					if err != nil {
						return err
					}
					paths[file] = edits
				}
				item[key] = paths
			default:
				if err := filterLocations(tree, child, depth+1); err != nil {
					return err
				}
			}
		}
	case []any:
		for _, child := range item {
			if err := filterLocations(tree, child, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}
