package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	panel "github.com/wyx2685/v2node/api/v2board"
	"github.com/xtls/xray-core/app/proxyman"
	vinbound "github.com/xtls/xray-core/proxy/vless/inbound"
	"github.com/xtls/xray-core/transport/internet/hysteria"
	"github.com/xtls/xray-core/transport/internet/reality"
	"github.com/xtls/xray-core/transport/internet/tls"
)

func TestRealityDestinationAndUnsetMinimumVersion(t *testing.T) {
	for _, tc := range []struct{ dest, want string }{
		{"", "camouflage.example:8443"}, {"127.0.0.1", "127.0.0.1:8443"},
		{"127.0.0.1:9443", "127.0.0.1:9443"}, {"2001:db8::1", "[2001:db8::1]:8443"},
		{"[2001:db8::1]:9443", "[2001:db8::1]:9443"},
	} {
		t.Run(tc.dest, func(t *testing.T) {
			node := &panel.NodeInfo{Type: "vless", Security: panel.Reality, Common: &panel.CommonNode{ListenIP: "127.0.0.1", ServerPort: 443, Network: "tcp", TlsSettings: panel.TlsSettings{
				Dest: tc.dest, ServerName: "camouflage.example", ServerPort: "8443", PrivateKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAE", ShortId: "0123",
			}}}
			built, err := buildInbound(node, "reality-target")
			if err != nil {
				t.Fatal(err)
			}
			r, _ := built.ReceiverSettings.GetInstance()
			s, _ := r.(*proxyman.ReceiverConfig).StreamSettings.SecuritySettings[0].GetInstance()
			got := s.(*reality.Config)
			if got.Dest != tc.want || len(got.MinClientVer) != 0 {
				t.Fatalf("dest=%s min=%v", got.Dest, got.MinClientVer)
			}
		})
	}
}

func TestVLESSEncryptionMultiplePrivateKeysReachCore(t *testing.T) {
	keys := []string{"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAE", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAI"}
	node := &panel.NodeInfo{Type: "vless", Common: &panel.CommonNode{ListenIP: "127.0.0.1", ServerPort: 443, Network: "tcp", Encryption: "mlkem768x25519plus", EncryptionSettings: panel.EncSettings{Mode: "native", Ticket: "0s", PrivateKey: "ignored", PrivateKeys: keys}}}
	built, err := buildInbound(node, "encryption-keys")
	if err != nil {
		t.Fatal(err)
	}
	settings, err := built.ProxySettings.GetInstance()
	if err != nil {
		t.Fatal(err)
	}
	if got := settings.(*vinbound.Config).Decryption; got != keys[0]+"."+keys[1] {
		t.Fatalf("decryption keys not preserved: %q", got)
	}
}

func TestPanelRealitySecuritySettingsReachInbound(t *testing.T) {
	for _, name := range []string{"snake", "camel"} {
		t.Run(name, func(t *testing.T) {
			settings := map[string]any{
				"server_name": "camouflage.example", "server_names": []string{"first.example", "second.example"},
				"dest": "127.0.0.1:8443", "server_port": "443",
				"private_key": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAE", "short_ids": []string{"0123", "4567"},
			}
			minKey, seedKey, upKey, downKey := "min_client_ver", "mldsa65_seed", "limit_fallback_upload", "limit_fallback_download"
			if name == "camel" {
				minKey, seedKey, upKey, downKey = "minClientVer", "mldsa65Seed", "limitFallbackUpload", "limitFallbackDownload"
			}
			settings[minKey] = "26.3.27"
			settings[seedKey] = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAI"
			settings[upKey] = map[string]uint64{"afterBytes": 4096, "bytesPerSec": 1024, "burstBytesPerSec": 2048}
			settings[downKey] = map[string]uint64{"afterBytes": 8192, "bytesPerSec": 2048, "burstBytesPerSec": 4096}
			raw, _ := json.Marshal(settings)
			var tlsSettings panel.TlsSettings
			if err := json.Unmarshal(raw, &tlsSettings); err != nil {
				t.Fatal(err)
			}
			node := &panel.NodeInfo{Type: "vless", Security: panel.Reality, Common: &panel.CommonNode{
				ListenIP: "127.0.0.1", ServerPort: 443, Network: "tcp", TlsSettings: tlsSettings,
			}}
			built, err := buildInbound(node, "security-test")
			if err != nil {
				t.Fatal(err)
			}
			receiver, _ := built.ReceiverSettings.GetInstance()
			security, _ := receiver.(*proxyman.ReceiverConfig).StreamSettings.SecuritySettings[0].GetInstance()
			got := security.(*reality.Config)
			if got.Dest != "127.0.0.1:8443" || !reflect.DeepEqual(got.MinClientVer, []byte{26, 3, 27}) ||
				len(got.Mldsa65Seed) != 32 || got.Mldsa65Seed[31] != 2 ||
				got.LimitFallbackUpload.GetBytesPerSec() != 1024 || got.LimitFallbackDownload.GetAfterBytes() != 8192 ||
				!reflect.DeepEqual(got.ServerNames, []string{"first.example", "second.example"}) || len(got.ShortIds) != 2 {
				t.Fatalf("security settings not preserved: dest=%s min=%v seedLen=%d upload=%v download=%v names=%v ids=%d", got.Dest, got.MinClientVer, len(got.Mldsa65Seed), got.LimitFallbackUpload, got.LimitFallbackDownload, got.ServerNames, len(got.ShortIds))
			}
		})
	}
}

func TestPanelTLSALPNReachesInbound(t *testing.T) {
	for _, tc := range []struct {
		name, settings string
		want           []string
	}{
		{"xhttp_h3", `{"alpn":["h3"]}`, []string{"h3"}},
		{"default", `{}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var settings panel.TlsSettings
			if err := json.Unmarshal([]byte(tc.settings), &settings); err != nil {
				t.Fatal(err)
			}
			// Config construction reads PEM bytes; the integration suite performs real TLS.
			cert := filepath.Join(t.TempDir(), "cert.pem")
			if err := os.WriteFile(cert, []byte("test certificate bytes"), 0600); err != nil {
				t.Fatal(err)
			}
			node := &panel.NodeInfo{Type: "vless", Security: panel.Tls, Common: &panel.CommonNode{
				ListenIP: "127.0.0.1", ServerPort: 443, Network: "xhttp", NetworkSettings: json.RawMessage(`{"path":"/test"}`),
				TlsSettings: settings, CertInfo: &panel.CertInfo{CertMode: "file", CertFile: cert, KeyFile: cert},
			}}
			config, err := buildInbound(node, "test")
			if err != nil {
				t.Fatal(err)
			}
			receiver, err := config.ReceiverSettings.GetInstance()
			if err != nil {
				t.Fatal(err)
			}
			security, err := receiver.(*proxyman.ReceiverConfig).StreamSettings.SecuritySettings[0].GetInstance()
			if err != nil {
				t.Fatal(err)
			}
			if got := security.(*tls.Config).NextProtocol; !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ALPN = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHysteria2CongestionAndSafeMasquerade(t *testing.T) {
	cert := filepath.Join(t.TempDir(), "cert.pem")
	if err := os.WriteFile(cert, []byte("test certificate bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	baseNode := func(ignore bool, up, down int, netSettings string) *panel.NodeInfo {
		var raw json.RawMessage
		if netSettings != "" {
			raw = json.RawMessage(netSettings)
		}
		return &panel.NodeInfo{
			Type:     "hysteria2",
			Security: panel.Tls,
			Common: &panel.CommonNode{
				ListenIP:                "0.0.0.0",
				ServerPort:              2053,
				Network:                 "tcp",
				NetworkSettings:         raw,
				UpMbps:                  up,
				DownMbps:                down,
				Ignore_Client_Bandwidth: ignore,
				CertInfo:                &panel.CertInfo{CertMode: "file", CertFile: cert, KeyFile: cert},
			},
		}
	}

	// Ignore_Client_Bandwidth=true must explicitly force BBR, and empty/legacy network_settings gets safe HTML 404 masquerade.
	for _, netSettings := range []string{"", `{"headers":{}}`} {
		built, err := buildInbound(baseNode(true, 0, 0, netSettings), "hy2-bbr")
		if err != nil {
			t.Fatal(err)
		}
		receiver, err := built.ReceiverSettings.GetInstance()
		if err != nil {
			t.Fatal(err)
		}
		stream := receiver.(*proxyman.ReceiverConfig).StreamSettings
		if stream.QuicParams == nil || stream.QuicParams.Congestion != "bbr" {
			t.Fatalf("expected forced bbr congestion, got %+v", stream.QuicParams)
		}
		ts, err := stream.TransportSettings[0].GetSettings().GetInstance()
		if err != nil {
			t.Fatal(err)
		}
		hc := ts.(*hysteria.Config)
		if hc.MasqType != "string" || hc.MasqStringStatusCode != 404 || hc.MasqStringHeaders["Content-Type"] != "text/html; charset=utf-8" {
			t.Fatalf("unexpected default masquerade: type=%q status=%d headers=%v", hc.MasqType, hc.MasqStringStatusCode, hc.MasqStringHeaders)
		}
	}

	// Explicit bandwidth without ignore_client_bandwidth uses force-brutal.
	built, err := buildInbound(baseNode(false, 100, 200, ""), "hy2-brutal")
	if err != nil {
		t.Fatal(err)
	}
	receiver, _ := built.ReceiverSettings.GetInstance()
	qp := receiver.(*proxyman.ReceiverConfig).StreamSettings.QuicParams
	if qp == nil || qp.Congestion != "force-brutal" {
		t.Fatalf("expected force-brutal congestion, got %+v", qp)
	}

	// External proxy masquerade must be rejected to prevent open CDN abuse.
	for _, bad := range []string{
		`{"masquerade":{"type":"proxy","url":"https://example.com"}}`,
		`{"masquerade":{"type":"proxy","url":"http://8.8.8.8:80"}}`,
		`{"masquerade":{"type":"proxy","url":"unix://example.com/run/site.sock"}}`,
	} {
		if _, err := buildInbound(baseNode(true, 0, 0, bad), "hy2-bad-proxy"); err == nil {
			t.Fatalf("expected external proxy masquerade to be rejected: %s", bad)
		}
	}

	// Loopback proxy, custom string, and absolute file masquerade are allowed.
	for _, tc := range []struct {
		name, settings, wantType, wantURL, wantDir, wantContent string
		wantStatus                                              int32
	}{
		{"loopback_proxy", `{"masquerade":{"type":"proxy","url":"http://127.0.0.1:8080"}}`, "proxy", "http://127.0.0.1:8080", "", "", 0},
		{"unix_proxy", `{"masquerade":{"type":"proxy","url":"unix:///run/site.sock"}}`, "proxy", "unix:///run/site.sock", "", "", 0},
		{"string", `{"masquerade":{"type":"string","status_code":200,"content":"ok","headers":{"Content-Type":"text/plain"}}}`, "string", "", "", "ok", 200},
		{"file", `{"masquerade":{"type":"file","dir":"/var/www/masq"}}`, "file", "", "/var/www/masq", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			built, err := buildInbound(baseNode(true, 0, 0, tc.settings), "hy2-"+tc.name)
			if err != nil {
				t.Fatal(err)
			}
			receiver, _ := built.ReceiverSettings.GetInstance()
			ts, err := receiver.(*proxyman.ReceiverConfig).StreamSettings.TransportSettings[0].GetSettings().GetInstance()
			if err != nil {
				t.Fatal(err)
			}
			hc := ts.(*hysteria.Config)
			if hc.MasqType != tc.wantType || hc.MasqUrl != tc.wantURL || hc.MasqFile != tc.wantDir || hc.MasqString != tc.wantContent || hc.MasqStringStatusCode != tc.wantStatus {
				t.Fatalf("unexpected masquerade config: %+v", hc)
			}
		})
	}
}
