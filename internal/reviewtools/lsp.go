package reviewtools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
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
	// ToolCache holds persistent per-project caches; empty keeps them private.
	ToolCache string `json:"-"`
}

type NavigationResult struct {
	Actions []string        `json:"actions"`
	Result  json.RawMessage `json:"result"`
	// Omitted counts result locations outside the review snapshot, such as
	// standard library definitions, that were left out of Result.
	Omitted int `json:"omitted,omitempty"`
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
func (n *Navigator) Navigate(parent context.Context, snapshot *Snapshot, request NavigationRequest) (NavigationResult, error) {
	if n.configErr != nil {
		return NavigationResult{}, n.configErr
	}
	return n.NavigateProject(parent, snapshot, request, "", n.profiles)
}

func (n *Navigator) NavigateProject(parent context.Context, snapshot *Snapshot, request NavigationRequest, project string, profiles []LSPProfile) (NavigationResult, error) {
	empty := NavigationResult{Actions: []string{}}
	if !sourcePath(request.Path) {
		return empty, errors.New("invalid navigation path")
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

	workspace := snapshotLanguageWorkspace(snapshot, tree, project, request.Path, request.Side, request.ToolCache, *profile)
	action := request.Action
	if !slices.ContainsFunc(lspActions, func(known lspAction) bool { return known.name == action }) {
		action = "capabilities"
	}
	return n.dispatch(parent, workspace, *profile, action, func(ctx context.Context, session *languageSession) (NavigationResult, error) {
		return session.navigate(ctx, snapshot, tree, string(source), request, params, atSymbol)
	})
}

func snapshotLanguageWorkspace(snapshot *Snapshot, tree, project, path, side, cache string, profile LSPProfile) languageWorkspace {
	workspace := languageWorkspace{tree: tree, root: projectRoot(tree, path, profile.RootMarkers), profile: profile.Name, project: project}
	if cache != "" && project != "" && navigationCacheAllowed(snapshot, side, profile) {
		// A cache that cannot be prepared only costs speed.
		workspace.cache, _ = projectCache(cache, lspCacheKind, project, profile.Name, profile.Command, profile.RuntimePaths, time.Now())
	}
	return workspace
}

func (s *languageSession) navigate(ctx context.Context, snapshot *Snapshot, tree, source string, request NavigationRequest, params map[string]any, atSymbol bool) (NavigationResult, error) {
	empty := NavigationResult{Actions: []string{}}
	var action lspAction
	for _, candidate := range lspActions {
		if s.available[candidate.capability] {
			empty.Actions = append(empty.Actions, candidate.name)
			if request.Action == candidate.name {
				action = candidate
			}
		}
	}
	if request.Action == "capabilities" && (!atSymbol || !s.available["codeActionProvider"]) {
		return empty, nil
	}
	if !atSymbol && action.method == "" {
		if request.Action == "codeAction" && request.Column == 0 {
			return empty, nil
		}
		return empty, ErrNavigationUnsupported
	}
	if err := s.openDocument(sourceURI(filepath.Join(tree, filepath.FromSlash(request.Path))), source); err != nil {
		return empty, err
	}
	if atSymbol {
		// An advertised provider can still have no fix at this position.
		raw, err := s.client.call(ctx, "textDocument/codeAction", params)
		if err != nil || !hasEnabledCodeAction(raw) {
			empty.Actions = slices.DeleteFunc(empty.Actions, func(method string) bool { return method == "codeAction" })
		}
		return empty, nil
	}
	response, err := s.client.call(ctx, action.method, params)
	if err != nil {
		return empty, err
	}
	if action.name == "codeAction" && s.client.resolveCodeActions {
		response, err = s.client.resolveActions(ctx, response)
		if err != nil {
			return empty, err
		}
	}
	empty.Result, empty.Omitted, err = sanitizeNavigation(tree, response)
	if request.Action != "documentSymbol" && request.Action != "codeAction" &&
		(errors.Is(err, ErrNavigationLocation) || err == nil && emptyNavigationResult(empty.Result)) {
		if snapshot.NavigationLimited() {
			return empty, ErrNavigationContext
		}
	}
	return empty, err
}

func (s *languageSession) openDocument(uri, source string) error {
	if s.document == uri {
		return nil
	}
	if s.document != "" {
		if err := s.client.notify("textDocument/didClose", map[string]any{
			"textDocument": map[string]string{"uri": s.document},
		}); err != nil {
			return err
		}
	}
	s.documentVersion++
	s.client.watchDiagnostics(uri, s.documentVersion)
	document := map[string]any{"uri": uri, "languageId": s.client.profile.LanguageID, "version": s.documentVersion, "text": source}
	if err := s.client.notify("textDocument/didOpen", map[string]any{"textDocument": document}); err != nil {
		return err
	}
	s.document = uri
	return nil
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
	writing            sync.Mutex
	responses          chan rpcMessage
	readDone           chan struct{}
	readErr            error
	cancel             context.CancelFunc
	id                 uint64
	root               string
	profile            LSPProfile
	resolveCodeActions bool
	pullDiagnostics    bool
	diagnostics        diagnosticInbox
}

func openLanguageServer(ctx context.Context, cancel context.CancelFunc, tree, root, cache string, profile LSPProfile) (*lspClient, func(), error) {
	command, cleanup, err := newIsolatedCommand(ctx, tree, root, profile.Command, profile.RuntimePaths, goCaches{
		modules: profile.GoModuleCache,
		build:   profile.GoBuildCache,
		project: cache,
	})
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
	client := &lspClient{
		input: input, root: root, profile: profile, cancel: cancel,
		responses: make(chan rpcMessage, 1), readDone: make(chan struct{}),
	}
	go client.read(bufio.NewReader(output))
	// Wait closes this end of the stdout pipe once the server exits, which
	// unblocks the reader even when a descendant outside the process group
	// still holds the write end. Draining readDone first would hang on it.
	closeServer := func() {
		_ = command.Cancel()
		_ = command.Wait()
		<-client.readDone
		cleanup()
	}
	return client, closeServer, nil
}

func (c *lspClient) initialize() (map[string]bool, error) {
	options := c.profile.InitializationOptions
	if usesGopls(c.profile) {
		if _, configured := options["pullDiagnostics"]; !configured {
			options = maps.Clone(options)
			if options == nil {
				options = make(map[string]any)
			}
			options["pullDiagnostics"] = true
		}
	}
	params := map[string]any{
		"processId":             nil,
		"rootUri":               sourceURI(c.root),
		"rootPath":              c.root,
		"workspaceFolders":      c.folders(),
		"initializationOptions": options,
		"capabilities": map[string]any{
			"general":   map[string]any{"positionEncodings": []string{"utf-16"}},
			"workspace": map[string]bool{"configuration": true, "workspaceFolders": true},
			"textDocument": map[string]any{
				"documentSymbol":     map[string]bool{"hierarchicalDocumentSymbolSupport": true},
				"hover":              map[string]any{"contentFormat": []string{"plaintext", "markdown"}},
				"diagnostic":         map[string]bool{"relatedDocumentSupport": false},
				"publishDiagnostics": map[string]bool{"versionSupport": true},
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
	raw, err := c.call(context.Background(), "initialize", params)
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
	if provider := bytes.TrimSpace(result.Capabilities["diagnosticProvider"]); len(provider) != 0 {
		c.pullDiagnostics = provider[0] == '{'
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

func (c *lspClient) resolveActions(ctx context.Context, response json.RawMessage) (json.RawMessage, error) {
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
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		preview, err := c.call(ctx, "codeAction/resolve", action)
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

func (c *lspClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.id++
	requestID := c.id
	if err := c.send(map[string]any{"jsonrpc": "2.0", "id": requestID, "method": method, "params": params}); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() {
		_ = c.notify("$/cancelRequest", map[string]uint64{"id": requestID})
	})
	defer stop()
	select {
	case <-c.readDone:
		return nil, c.readErr
	case message := <-c.responses:
		if string(message.ID) != strconv.FormatUint(requestID, 10) {
			c.cancel()
			return nil, errors.New("language server returned an unexpected response ID")
		}
		if len(message.Error) > 0 && string(message.Error) != "null" {
			return nil, ErrNavigationRejected
		}
		if len(message.Result) == 0 {
			c.cancel()
			return nil, errors.New("language server response omitted its result")
		}
		return message.Result, nil
	}
}

// Collect diagnostics and answer server requests even between navigation calls.
func (c *lspClient) read(output *bufio.Reader) {
	defer close(c.readDone)
	defer c.cancel()
	for {
		message, err := readMessage(output)
		if err != nil {
			c.readErr = err
			return
		}
		if message.Method != "" {
			if message.Method == "textDocument/publishDiagnostics" && len(message.ID) == 0 {
				c.publishDiagnostics(message.Params)
			}
			if len(message.ID) != 0 {
				if err := c.answer(message); err != nil {
					c.readErr = err
					return
				}
			}
			continue
		}
		select {
		case c.responses <- message:
		default:
			c.readErr = errors.New("language server sent an unexpected response")
			return
		}
	}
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
	c.writing.Lock()
	defer c.writing.Unlock()
	if _, err := fmt.Fprintf(c.input, "Content-Length: %d\r\n\r\n", len(data)); err != nil {
		c.cancel()
		return errors.New("could not write language server message")
	}
	if _, err := c.input.Write(data); err != nil {
		c.cancel()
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

// Out-of-snapshot locations are dropped from lists, but an out-of-snapshot
// workspace edit fails whole because a partial preview would misrepresent it.
func sanitizeNavigation(tree string, raw json.RawMessage) (json.RawMessage, int, error) {
	if len(raw) > toolOutputLimit {
		return nil, 0, errors.New("language server result exceeds the output limit")
	}
	var result any
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, 0, errors.New("language server response is not valid JSON")
	}
	filter := newNavigationFilter(tree)
	result, err := filter.clean(result, 0)
	if err != nil {
		return nil, 0, err
	}
	if list, ok := result.([]any); ok && len(list) == 0 && filter.omitted > 0 {
		return nil, filter.omitted, ErrNavigationLocation
	}
	encoded, err := json.Marshal(result)
	return encoded, filter.omitted, err
}

type navigationFilter struct {
	tree    string
	scrub   *strings.Replacer
	omitted int
}

// Hover and detail text can quote absolute host paths. Snapshot paths
// become relative and the home directory becomes ~.
func newNavigationFilter(tree string) *navigationFilter {
	var replacements []string
	prefixes := []string{tree}
	if resolved, err := filepath.EvalSymlinks(tree); err == nil && resolved != tree {
		prefixes = append(prefixes, resolved)
	}
	for _, prefix := range prefixes {
		replacements = append(replacements, sourceURI(prefix)+"/", "", prefix+string(filepath.Separator), "")
	}
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) && home != string(filepath.Separator) {
		replacements = append(replacements, sourceURI(home), "file://~", home, "~")
	}
	return &navigationFilter{tree: tree, scrub: strings.NewReplacer(replacements...)}
}

func (f *navigationFilter) clean(value any, depth int) (any, error) {
	if depth > 48 {
		return nil, errors.New("language server response is too deeply nested")
	}
	switch item := value.(type) {
	case map[string]any:
		delete(item, "command")
		delete(item, "data")
		for key, child := range item {
			switch key {
			case "newText":
				// Replacement text belongs to the frozen source preview.
				// Redacting paths in it would change the edit being previewed.
				continue
			case "uri", "targetUri", "oldUri", "newUri":
				file, err := f.location(child)
				if err != nil {
					return nil, err
				}
				item[key] = file
			case "changes":
				changes, ok := child.(map[string]any)
				if !ok {
					return nil, errors.New("invalid workspace edit")
				}
				paths := make(map[string]any, len(changes))
				for uri, edits := range changes {
					file, err := toolPath(f.tree, f.tree, uri)
					if err != nil {
						return nil, err
					}
					if paths[file], err = f.clean(edits, depth+1); err != nil {
						return nil, err
					}
				}
				item[key] = paths
			default:
				cleaned, err := f.clean(child, depth+1)
				if err != nil {
					return nil, err
				}
				item[key] = cleaned
			}
		}
		return item, nil
	case []any:
		kept := item[:0]
		for _, child := range item {
			if depth == 0 && f.outsideLocation(child) {
				f.omitted++
				continue
			}
			cleaned, err := f.clean(child, depth+1)
			if err != nil {
				return nil, err
			}
			kept = append(kept, cleaned)
		}
		return kept, nil
	case string:
		return f.scrub.Replace(item), nil
	}
	return value, nil
}

func (f *navigationFilter) location(value any) (string, error) {
	uri, ok := value.(string)
	if !ok || !strings.HasPrefix(uri, "file://") {
		return "", errors.New("language server returned a non-file location")
	}
	file, err := toolPath(f.tree, f.tree, uri)
	if err != nil {
		return "", ErrNavigationLocation
	}
	return file, nil
}

// outsideLocation reports a Location or LocationLink list entry that points
// outside the snapshot.
func (f *navigationFilter) outsideLocation(value any) bool {
	item, ok := value.(map[string]any)
	if !ok {
		return false
	}
	uri, found := item["targetUri"]
	if !found {
		if _, ranged := item["range"]; !ranged {
			return false
		}
		if uri, found = item["uri"]; !found {
			return false
		}
	}
	_, err := f.location(uri)
	return err != nil
}
