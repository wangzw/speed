package eventsclient_test

import (
	"testing"

	"github.com/vislake/speed/pkg/mcp/eventsclient"
)

// TestExportedWireConstantsArePinned fixes every exported wire constant to its
// literal value, so a change to one cannot pass unnoticed by the tests that
// consume it.
func TestExportedWireConstantsArePinned(t *testing.T) {
	cases := []struct {
		name string
		got  any
		want any
	}{
		{"ProtocolVersion", eventsclient.ProtocolVersion, "2026-07-28"},
		{"ExtensionID", eventsclient.ExtensionID, "io.modelcontextprotocol/events"},

		{"MethodList", eventsclient.MethodList, "events/list"},
		{"MethodStream", eventsclient.MethodStream, "events/stream"},
		{"MethodActive", eventsclient.MethodActive, "notifications/events/active"},
		{"MethodEvent", eventsclient.MethodEvent, "notifications/events/event"},
		{"MethodHeartbeat", eventsclient.MethodHeartbeat, "notifications/events/heartbeat"},
		{"MethodError", eventsclient.MethodError, "notifications/events/error"},
		{"MethodTerminated", eventsclient.MethodTerminated, "notifications/events/terminated"},

		{"HeaderProtocolVersion", eventsclient.HeaderProtocolVersion, "Mcp-Protocol-Version"},
		{"HeaderMethod", eventsclient.HeaderMethod, "Mcp-Method"},
		{"HeaderName", eventsclient.HeaderName, "Mcp-Name"},

		{"MetaProtocolVersion", eventsclient.MetaProtocolVersion, "io.modelcontextprotocol/protocolVersion"},
		{"MetaClientInfo", eventsclient.MetaClientInfo, "io.modelcontextprotocol/clientInfo"},
		{"MetaClientCapabilities", eventsclient.MetaClientCapabilities, "io.modelcontextprotocol/clientCapabilities"},
		{"MetaSubscriptionID", eventsclient.MetaSubscriptionID, "io.modelcontextprotocol/subscriptionId"},

		{"ResultTypeComplete", eventsclient.ResultTypeComplete, "complete"},
		{"DeliveryPush", eventsclient.DeliveryPush, "push"},

		{"CodeHeaderMismatch", eventsclient.CodeHeaderMismatch, -32020},
		{"CodeUnsupportedVersion", eventsclient.CodeUnsupportedVersion, -32022},
		{"CodeNotFound", eventsclient.CodeNotFound, -32023},
		{"CodeForbidden", eventsclient.CodeForbidden, -32024},
		{"CodeInvalidParams", eventsclient.CodeInvalidParams, -32602},
		{"CodeInternalError", eventsclient.CodeInternalError, -32603},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Errorf("%s is %v, want the pinned literal %v", tc.name, tc.got, tc.want)
			}
		})
	}
}
