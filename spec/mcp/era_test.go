package mcp_test

import (
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// T-01-11-2
// FR-002 AC1
func TestMCP_Both_Stdio_ToolsListAndReadCall(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t)
			c := connect(t, ts, era, tpStdio)

			if c.negotiated != era {
				t.Errorf("negotiated protocol version = %q, want %q", c.negotiated, era)
			}

			found := false
			for _, n := range c.listNames() {
				if n == "server_diagnostics" {
					found = true
				}
			}
			if !found {
				t.Errorf("tools/list = %v, want it to contain server_diagnostics", c.listNames())
			}

			res := c.call("server_diagnostics", map[string]any{})
			if res.IsError {
				t.Fatalf("server_diagnostics returned isError: %+v", res.StructuredContent)
			}
			if got := structured(t, res)["era"]; got != era {
				t.Errorf("server_diagnostics era = %v, want %q", got, era)
			}
		})
	}
}

// T-01-11-3
// FR-002 AC2
func TestMCP_Both_HTTP_SessionsPerEra(t *testing.T) {
	ts := newServer(t)

	t.Run("modern-is-stateless", func(t *testing.T) {
		c := connect(t, ts, eraModern, tpHTTPStateless)
		c.call("server_diagnostics", map[string]any{})
		c.listNames()

		resp, _ := c.sessionHeaders()
		if len(resp) == 0 {
			t.Fatal("no HTTP responses were recorded")
		}
		for i, id := range resp {
			if id != "" {
				t.Errorf("response %d carries Mcp-Session-Id %q, want none", i, id)
			}
		}
		eventually(t, "no live SDK sessions after stateless requests", func() bool {
			return ts.srv.Stats().Sessions == 0
		})
	})

	t.Run("legacy-is-stateful", func(t *testing.T) {
		c := connect(t, ts, eraLegacy, tpHTTPStateful)
		c.call("server_diagnostics", map[string]any{})
		c.listNames()

		resp, req := c.sessionHeaders()
		if len(resp) == 0 || len(req) < 2 {
			t.Fatalf("recorded %d responses and %d requests, want at least 1 and 2", len(resp), len(req))
		}
		id := resp[0]
		if id == "" {
			t.Fatal("the initialize response has no Mcp-Session-Id")
		}
		if req[0] != "" {
			t.Errorf("the initialize request carries Mcp-Session-Id %q, want none", req[0])
		}
		for i, got := range req[1:] {
			if got != id {
				t.Errorf("request %d carries Mcp-Session-Id %q, want %q", i+1, got, id)
			}
		}
		for i, got := range resp {
			if got != "" && got != id {
				t.Errorf("response %d carries Mcp-Session-Id %q, want %q", i, got, id)
			}
		}
		eventually(t, "exactly one live SDK session", func() bool {
			return ts.srv.Stats().Sessions == 1
		})
	})
}

// confirmCase is one row of the probe tables: an era over a transport.
type confirmCase struct {
	name string
	era  string
	kind transportKind
}

var confirmCases = []confirmCase{
	{"modern-httpStateless", eraModern, tpHTTPStateless},
	{"modern-stdio", eraModern, tpStdio},
	{"legacy-httpStateful", eraLegacy, tpHTTPStateful},
	{"legacy-stdio", eraLegacy, tpStdio},
}

// requireProbeForm checks that a form asked by the probe has the expected message and a
// flat object schema with one boolean property "approve".
func requireProbeForm(t *testing.T, params *mcp.ElicitParams) {
	t.Helper()
	if params.Message != probeMessage {
		t.Errorf("form message = %q, want %q", params.Message, probeMessage)
	}
	schema, _ := normalize(t, params.RequestedSchema).(map[string]any)
	if schema == nil {
		t.Fatalf("form schema is not an object: %#v", params.RequestedSchema)
	}
	if schema["type"] != "object" {
		t.Errorf("form schema type = %v, want object", schema["type"])
	}
	props, _ := schema["properties"].(map[string]any)
	approve, _ := props["approve"].(map[string]any)
	if approve == nil || approve["type"] != "boolean" {
		t.Errorf("form schema properties.approve = %v, want a boolean property", props["approve"])
	}
}

// answer is what the simulated human replies to the probe form.
type answer struct {
	action   string
	content  map[string]any
	approved bool
}

var (
	answerApprove = answer{action: "accept", content: map[string]any{"approve": true}, approved: true}
	answerDecline = answer{action: "decline", approved: false}
)

// runConfirmProbe drives spec_confirm_probe through one case and checks the result and the
// handler rounds. Modern clients get the raw input-required result and retry by hand;
// legacy clients are asked through form elicitation.
func runConfirmProbe(t *testing.T, tc confirmCase, ans answer) {
	t.Helper()
	probeOpt, probe := withConfirmProbe()
	ts := newServer(t, probeOpt)

	var final *mcp.CallToolResult
	elicits := 0

	switch tc.era {
	case eraModern:
		c := connect(t, ts, tc.era, tc.kind, withManualRoundTrips())
		first := c.call("spec_confirm_probe", map[string]any{})
		if !first.NeedsInput() {
			t.Fatalf("first call did not ask for input: %+v", first)
		}
		if len(first.InputRequests) != 1 {
			t.Fatalf("first call has %d input requests, want 1", len(first.InputRequests))
		}
		if first.RequestState == "" {
			t.Error("first call has an empty requestState")
		}
		responses := mcp.InputResponseMap{}
		for key, req := range first.InputRequests {
			params, ok := req.(*mcp.ElicitParams)
			if !ok {
				t.Fatalf("input request %q is %T, want *mcp.ElicitParams", key, req)
			}
			requireProbeForm(t, params)
			responses[key] = &mcp.ElicitResult{Action: ans.action, Content: ans.content}
		}
		var err error
		final, err = c.cs.CallTool(opCtx(t), &mcp.CallToolParams{
			Name:           "spec_confirm_probe",
			Arguments:      map[string]any{},
			InputResponses: responses,
			RequestState:   first.RequestState,
		})
		if err != nil {
			t.Fatalf("second call: %v", err)
		}

	case eraLegacy:
		var mu sync.Mutex
		c := connect(t, ts, tc.era, tc.kind, withElicitation(
			func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
				mu.Lock()
				elicits++
				mu.Unlock()
				requireProbeForm(t, req.Params)
				return &mcp.ElicitResult{Action: ans.action, Content: ans.content}, nil
			}))
		final = c.call("spec_confirm_probe", map[string]any{})
		mu.Lock()
		defer mu.Unlock()
		if elicits != 1 {
			t.Errorf("elicitation handler ran %d times, want 1", elicits)
		}
	}

	if final.NeedsInput() {
		t.Fatalf("final result still asks for input: %+v", final)
	}
	if final.IsError {
		t.Fatalf("final result is an error: %+v", final.StructuredContent)
	}
	want := map[string]any{"approved": ans.approved}
	if got := structured(t, final); !reflect.DeepEqual(got, want) {
		t.Errorf("structuredContent = %v, want %v", got, want)
	}

	calls := probe.snapshot()
	if len(calls) != 2 {
		t.Fatalf("handler ran %d rounds, want 2", len(calls))
	}
	if calls[0].Responses != nil || calls[0].State != "" {
		t.Errorf("round 1 = %+v, want no responses and no state", calls[0])
	}
	if calls[1].Responses == nil || calls[1].Responses.Action != ans.action {
		t.Errorf("round 2 responses = %+v, want action %q", calls[1].Responses, ans.action)
	}
	if calls[1].State != probeState {
		t.Errorf("round 2 state = %q, want %q", calls[1].State, probeState)
	}
	for i, c := range calls {
		if c.Era != tc.era {
			t.Errorf("round %d era = %q, want %q", i+1, c.Era, tc.era)
		}
		if c.Tool != "spec_confirm_probe" {
			t.Errorf("round %d tool = %q, want spec_confirm_probe", i+1, c.Tool)
		}
	}
}

// T-01-11-4
// FR-002 AC3
func TestMCP_Both_ConfirmProbe_MRTRvsElicitation(t *testing.T) {
	for _, tc := range confirmCases {
		t.Run(tc.name, func(t *testing.T) { runConfirmProbe(t, tc, answerApprove) })
	}
}

// T-01-11-5
// FR-002 AC3
func TestMCP_Both_ConfirmProbe_Decline(t *testing.T) {
	for _, tc := range confirmCases {
		t.Run(tc.name, func(t *testing.T) { runConfirmProbe(t, tc, answerDecline) })
	}
}

// T-01-11-6
// FR-002 AC2
func TestMCP_Both_HTTP_SingleEndpointConcurrentEras(t *testing.T) {
	const perEra = 4
	const callsEach = 3

	ts := newServer(t)
	ts.endpoint() // start the HTTP server before any goroutine needs it

	var wg sync.WaitGroup
	run := func(id int, era string, kind transportKind) {
		defer wg.Done()
		c, err := tryConnect(t, ts, era, kind)
		if err != nil {
			t.Errorf("client %d (%s): connect: %v", id, era, err)
			return
		}
		defer c.cs.Close()
		for i := range callsEach {
			res, err := c.cs.CallTool(context.Background(), &mcp.CallToolParams{
				Name: "server_diagnostics", Arguments: map[string]any{},
			})
			if err != nil {
				t.Errorf("client %d (%s) call %d: %v", id, era, i, err)
				return
			}
			b, _ := json.Marshal(res.StructuredContent)
			var out struct {
				Era string `json:"era"`
			}
			if err := json.Unmarshal(b, &out); err != nil || res.IsError {
				t.Errorf("client %d (%s) call %d: bad result %s (isError=%v)", id, era, i, b, res.IsError)
				return
			}
			if out.Era != era {
				t.Errorf("client %d call %d: era = %q, want %q", id, i, out.Era, era)
			}
		}
	}

	for i := range perEra {
		wg.Add(2)
		go run(i, eraModern, tpHTTPStateless)
		go run(perEra+i, eraLegacy, tpHTTPStateful)
	}
	wg.Wait()
}
