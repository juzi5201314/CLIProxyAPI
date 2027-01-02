package pluginhost

import (
	"bytes"
	"context"
	"testing"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/pluginwire"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

type responseTransformTestClient struct {
	registerJSON string
	calls        int
	lastMethod   string
	lastReq      pluginapi.ResponseTransformRequest
	transformFn  func(req pluginapi.ResponseTransformRequest) []byte
}

func (c *responseTransformTestClient) Call(_ context.Context, method string, request []byte) ([]byte, error) {
	c.lastMethod = method
	if method == pluginabi.MethodPluginRegister {
		return marshalRPCEnvelope(json.RawMessage(c.registerJSON))
	}
	c.calls++
	var decoded pluginapi.ResponseTransformRequest
	if errUnmarshal := json.Unmarshal(request, &decoded); errUnmarshal != nil {
		return nil, errUnmarshal
	}
	c.lastReq = decoded
	var body []byte
	if c.transformFn != nil {
		body = c.transformFn(decoded)
	}
	return marshalRPCResult(pluginapi.PayloadResponse{Body: body})
}

func (c *responseTransformTestClient) Shutdown() {}

func TestResponseTransformScopeAndOmitRequestBodiesSchemaV17(t *testing.T) {
	client := &responseTransformTestClient{
		registerJSON: `{
			"schema_version": 17,
			"metadata": {"name": "scoped-resp", "version": "1.0.0"},
			"capabilities": {
				"response_before_translator": true,
				"response_before_translator_from_formats": ["Gemini"],
				"response_before_translator_to_formats": ["Claude"],
				"response_before_translator_omit_request_bodies": true,
				"response_translator": true,
				"response_translator_from_formats": ["custom-in"],
				"response_translator_to_formats": ["custom-out"],
				"response_translator_omit_request_bodies": true,
				"response_after_translator": true,
				"response_after_translator_from_formats": ["gemini"],
				"response_after_translator_to_formats": ["claude"],
				"response_after_translator_omit_request_bodies": true
			}
		}`,
		transformFn: func(req pluginapi.ResponseTransformRequest) []byte {
			return append(bytes.Clone(req.Body), "|ok"...)
		},
	}

	registered, errRegister := registerRPCPlugin(context.Background(), nil, "scoped-resp", client, pluginabi.MethodPluginRegister, nil)
	if errRegister != nil {
		t.Fatalf("registerRPCPlugin: %v", errRegister)
	}
	host := newHostWithRecords(capabilityRecord{id: "scoped-resp", plugin: registered})

	if host.HasActiveResponseBeforeNormalizerFor(sdktranslator.FormatCodex, sdktranslator.FormatOpenAIResponse) {
		t.Fatal("HasActiveResponseBeforeNormalizerFor(codex->openai-response) = true, want false")
	}
	if !host.HasActiveResponseBeforeNormalizerFor(sdktranslator.FormatGemini, sdktranslator.FormatClaude) {
		t.Fatal("HasActiveResponseBeforeNormalizerFor(gemini->claude) = false, want true")
	}
	if host.HasActiveResponseTranslatorFor(sdktranslator.FormatCodex, sdktranslator.FormatOpenAIResponse) {
		t.Fatal("HasActiveResponseTranslatorFor(codex->openai-response) = true, want false")
	}
	if !host.HasActiveResponseTranslatorFor(sdktranslator.Format("custom-in"), sdktranslator.Format("custom-out")) {
		t.Fatal("HasActiveResponseTranslatorFor(custom-in->custom-out) = false, want true")
	}
	if host.HasActiveResponseAfterNormalizerFor(sdktranslator.FormatCodex, sdktranslator.FormatOpenAIResponse) {
		t.Fatal("HasActiveResponseAfterNormalizerFor(codex->openai-response) = true, want false")
	}
	if !host.HasActiveResponseAfterNormalizerFor(sdktranslator.FormatGemini, sdktranslator.FormatClaude) {
		t.Fatal("HasActiveResponseAfterNormalizerFor(gemini->claude) = false, want true")
	}

	largeReq := bytes.Repeat([]byte("R"), 64<<10)
	// Non-matching format pair must skip RPC completely.
	gotSkipped := host.NormalizeResponseBefore(context.Background(), sdktranslator.FormatCodex, sdktranslator.FormatOpenAIResponse, "gpt-5.4", largeReq, largeReq, []byte("chunk"), true)
	if string(gotSkipped) != "chunk" || client.calls != 0 {
		t.Fatalf("non-matching format called plugin: got=%q calls=%d", gotSkipped, client.calls)
	}

	// Matching format pair calls plugin with omitted request bodies.
	gotBefore := host.NormalizeResponseBefore(context.Background(), sdktranslator.FormatGemini, sdktranslator.FormatClaude, "gemini-2.5", largeReq, largeReq, []byte("chunk"), true)
	if string(gotBefore) != "chunk|ok" || client.calls != 1 {
		t.Fatalf("matching before hook: got=%q calls=%d", gotBefore, client.calls)
	}
	if len(client.lastReq.OriginalRequest) != 0 || len(client.lastReq.TranslatedRequest) != 0 {
		t.Fatalf("before hook did not omit request bodies: orig=%d trans=%d", len(client.lastReq.OriginalRequest), len(client.lastReq.TranslatedRequest))
	}

	gotTranslate, okTranslate := host.TranslateResponse(context.Background(), sdktranslator.Format("custom-in"), sdktranslator.Format("custom-out"), "m", largeReq, largeReq, []byte("body"), false)
	if !okTranslate || string(gotTranslate) != "body|ok" || client.calls != 2 {
		t.Fatalf("matching translate hook: ok=%v got=%q calls=%d", okTranslate, gotTranslate, client.calls)
	}
	if len(client.lastReq.OriginalRequest) != 0 || len(client.lastReq.TranslatedRequest) != 0 {
		t.Fatalf("translate hook did not omit request bodies: orig=%d trans=%d", len(client.lastReq.OriginalRequest), len(client.lastReq.TranslatedRequest))
	}

	gotAfter := host.NormalizeResponseAfter(context.Background(), sdktranslator.FormatGemini, sdktranslator.FormatClaude, "gemini-2.5", largeReq, largeReq, []byte("chunk"), true)
	if string(gotAfter) != "chunk|ok" || client.calls != 3 {
		t.Fatalf("matching after hook: got=%q calls=%d", gotAfter, client.calls)
	}
	if len(client.lastReq.OriginalRequest) != 0 || len(client.lastReq.TranslatedRequest) != 0 {
		t.Fatalf("after hook did not omit request bodies: orig=%d trans=%d", len(client.lastReq.OriginalRequest), len(client.lastReq.TranslatedRequest))
	}
}

func TestResponseTransformScopeIgnoredOnLegacySchemaVersion(t *testing.T) {
	client := &responseTransformTestClient{
		registerJSON: `{
			"schema_version": 16,
			"metadata": {"name": "legacy-resp", "version": "1.0.0"},
			"capabilities": {
				"response_before_translator": true,
				"response_before_translator_from_formats": ["gemini"],
				"response_before_translator_omit_request_bodies": true
			}
		}`,
	}
	registered, errRegister := registerRPCPlugin(context.Background(), nil, "legacy-resp", client, pluginabi.MethodPluginRegister, nil)
	if errRegister != nil {
		t.Fatalf("registerRPCPlugin: %v", errRegister)
	}
	host := newHostWithRecords(capabilityRecord{id: "legacy-resp", plugin: registered})

	if !host.HasActiveResponseBeforeNormalizerFor(sdktranslator.FormatCodex, sdktranslator.FormatOpenAIResponse) {
		t.Fatal("legacy schema_version=16 must match all formats")
	}
	orig := []byte(`{"model":"gpt-5.4"}`)
	_ = host.NormalizeResponseBefore(context.Background(), sdktranslator.FormatCodex, sdktranslator.FormatOpenAIResponse, "gpt-5.4", orig, orig, []byte("chunk"), true)
	if client.calls != 1 {
		t.Fatalf("legacy plugin calls = %d, want 1", client.calls)
	}
	if !bytes.Equal(client.lastReq.OriginalRequest, orig) || !bytes.Equal(client.lastReq.TranslatedRequest, orig) {
		t.Fatal("legacy schema_version=16 must still receive OriginalRequest and TranslatedRequest")
	}
}

type noopWireClient struct{}

func (noopWireClient) Call(_ context.Context, _ string, _ []byte) ([]byte, error) {
	return []byte(`{"ok":true,"result":{}}`), nil
}

func (noopWireClient) Shutdown() {}

func TestV1StreamResponseNormalizerAvoidsPerChunkRequestCloningAndMarshaling(t *testing.T) {
	adapter := &rpcPluginAdapter{id: "v1-before", client: noopWireClient{}}
	host := newHostWithRecords(capabilityRecord{
		id: "v1-before",
		plugin: pluginapi.Plugin{
			SchemaVersion: 6,
			Capabilities: pluginapi.Capabilities{
				ResponseBeforeTranslator: rpcResponseNormalizer{
					rpcPluginAdapter: adapter,
					method:           pluginabi.MethodResponseNormalizeBefore,
				},
			},
		},
	})

	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := pluginwire.WithAttempt(parent)
	orig := bytes.Repeat([]byte("A"), 256<<10)
	trans := bytes.Repeat([]byte("B"), 256<<10)
	chunk := []byte(`data: {"type":"response.output_text.delta","delta":"hello"}`)

	// Warm up cached JSON prefix on first chunk.
	_ = host.NormalizeResponseBefore(ctx, sdktranslator.FormatCodex, sdktranslator.FormatOpenAIResponse, "gpt-5.4", orig, trans, chunk, true)

	res := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = host.NormalizeResponseBefore(ctx, sdktranslator.FormatCodex, sdktranslator.FormatOpenAIResponse, "gpt-5.4", orig, trans, chunk, true)
		}
	})
	// Without read-only borrowing + prefix caching this allocated >1.2 MB/op (2x bytes.Clone + full json.Marshal).
	if res.AllocedBytesPerOp() > 4096 {
		t.Fatalf("v1 stream NormalizeResponseBefore allocated %d B/op (%d allocs/op), want <= 4096 B/op", res.AllocedBytesPerOp(), res.AllocsPerOp())
	}
}
