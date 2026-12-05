package configmap_test

import (
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
)

func TestReadRouterIdentityResolvesOnlyAProvenValue(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  configmap.RouterIdentity
	}{
		{
			name: "define used by the template",
			files: map[string]string{
				"bird.conf":        "define OWNAS = 197269;\nrouter id 10.99.0.2;\ninclude \"bgp.d/*.conf\";\n",
				"bgp.d/peers.conf": "template bgp upstream {\n  local as OWNAS;\n}\n\nprotocol bgp AS8881_SR7A_V4 from upstream {\n  neighbor 10.77.4.2 as 8881;\n}\n",
			},
			want: configmap.RouterIdentity{RouterID: "10.99.0.2", LocalASN: 197269},
		},
		{
			name: "the define's name carries no meaning",
			files: map[string]string{
				"bird.conf": "define OWNAS = 197269;\nrouter id 10.99.0.2;\nprotocol bgp AS8881_SR7A_V4 {\n  local as 64500;\n  neighbor 10.77.4.2 as 8881;\n}\n",
			},
			want: configmap.RouterIdentity{RouterID: "10.99.0.2", LocalASN: 64500},
		},
		{
			name: "literal in the protocol block",
			files: map[string]string{
				"bird.conf": "router id 10.99.0.2;\nprotocol bgp AS8881_SR7A_V4 {\n  local as 64500;\n  neighbor 10.77.4.2 as 8881;\n}\n",
			},
			want: configmap.RouterIdentity{RouterID: "10.99.0.2", LocalASN: 64500},
		},
		{
			name: "combined local address and AS",
			files: map[string]string{
				"bird.conf": "router id 10.99.0.2;\nprotocol bgp AS8881_SR7A_V4 {\n  local 10.77.4.1 as 64500 port 179;\n  neighbor 10.77.4.2 as 8881;\n}\n",
			},
			want: configmap.RouterIdentity{RouterID: "10.99.0.2", LocalASN: 64500},
		},
		{
			name: "router id as a 32-bit number",
			files: map[string]string{
				"bird.conf": "router id 16909060;\nprotocol bgp one {\n  local as 64500;\n  neighbor 10.0.0.2 as 8881;\n}\n",
			},
			want: configmap.RouterIdentity{RouterID: "16909060", LocalASN: 64500},
		},
		{
			name: "dotted AS value",
			files: map[string]string{
				"bird.conf": "router id 10.99.0.2;\nprotocol bgp one {\n  local as 65535.65535;\n  neighbor 10.0.0.2 as 8881;\n}\n",
			},
			want: configmap.RouterIdentity{
				RouterID:       "10.99.0.2",
				LocalASNReason: "a BGP session's local AS is not a plain number or a define with one",
			},
		},
		{
			name: "sessions disagree",
			files: map[string]string{
				"bird.conf": "router id 10.99.0.2;\nprotocol bgp one {\n  local as 64500;\n  neighbor 10.0.0.2 as 8881;\n}\nprotocol bgp two {\n  local as 64501;\n  neighbor 10.0.0.6 as 8882;\n}\n",
			},
			want: configmap.RouterIdentity{
				RouterID:       "10.99.0.2",
				LocalASNReason: "the BGP sessions use more than one local AS",
			},
		},
		{
			name: "symbol without a numeric define",
			files: map[string]string{
				"bird.conf": "router id 10.99.0.2;\nprotocol bgp one {\n  local as OWNAS;\n  neighbor 10.0.0.2 as 8881;\n}\n",
			},
			want: configmap.RouterIdentity{
				RouterID:       "10.99.0.2",
				LocalASNReason: "a BGP session's local AS is not a plain number or a define with one",
			},
		},
		{
			name: "the peer's own statement overrides its template",
			files: map[string]string{
				"bird.conf": "template bgp upstream {\n  local as 64500;\n}\nprotocol bgp one from upstream {\n  local as 64501;\n  neighbor 10.0.0.2 as 8881;\n}\n",
			},
			want: configmap.RouterIdentity{LocalASN: 64501, RouterIDReason: "the config states no router id"},
		},
		{
			name: "two router ids",
			files: map[string]string{
				"bird.conf": "router id 10.99.0.1;\nrouter id 10.99.0.2;\nprotocol bgp one {\n  local as 64500;\n  neighbor 10.0.0.2 as 8881;\n}\n",
			},
			want: configmap.RouterIdentity{
				RouterIDReason: "the config states more than one router id",
				LocalASN:       64500,
			},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			parsed, _ := parseConfigFiles(t, test.files)
			if got := configmap.ReadRouterIdentity(parsed); got != test.want {
				t.Errorf("ReadRouterIdentity = %+v, want %+v", got, test.want)
			}
		})
	}
}
