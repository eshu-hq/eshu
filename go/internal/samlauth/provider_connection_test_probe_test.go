// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package samlauth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
)

// samlProbeTransport is a counting RoundTripper that serves canned IdP
// metadata XML.
type samlProbeTransport struct {
	hits atomic.Int64
	body string
}

func (t *samlProbeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.hits.Add(1)
	return &http.Response{
		StatusCode:    http.StatusOK,
		Status:        "200 OK",
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        http.Header{"Content-Type": []string{"application/xml"}},
		Body:          io.NopCloser(strings.NewReader(t.body)),
		ContentLength: int64(len(t.body)),
		Request:       req,
	}, nil
}

const samlProbeEntityID = "https://idp.example.test/saml"

// samlProbeMetadataXML builds valid IdP metadata expiring one hour from now
// (TestConnection validates against the real clock).
func samlProbeMetadataXML(t *testing.T) string {
	t.Helper()
	return testIDPMetadata(testIDPMetadataInput{
		EntityID: samlProbeEntityID,
		SSOURL:   "https://idp.example.test/app/eshu/sso/saml",
		Certs:    []string{testCertificateBase64(t)},
		Until:    time.Now().Add(time.Hour),
	})
}

// samlProbeSealedSecret seals fresh SP signing material for pc_1/rev_1.
func samlProbeSealedSecret(t *testing.T, kr *secretcrypto.Keyring) string {
	t.Helper()
	keyPEM, certPEM, _, _ := testSPSigningMaterialPEM(t)
	secretJSON, err := json.Marshal(samlConnectionTestSecret{SPPrivateKey: keyPEM, SPCertificate: certPEM})
	if err != nil {
		t.Fatalf("marshal secret: %v", err)
	}
	sealed, err := kr.Seal(secretJSON, []byte(ProviderSecretAAD("pc_1", "rev_1")))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	return sealed
}

// TestTestConnectionNilProbeFailsClosedForMetadataURL proves a nil probe
// errors when metadata must be fetched, instead of building its own
// transport (issue #11862).
func TestTestConnectionNilProbeFailsClosedForMetadataURL(t *testing.T) {
	t.Parallel()
	kr := testSAMLDBProviderKeyring(t)
	sealed := samlProbeSealedSecret(t, kr)

	_, err := TestConnection(context.Background(), nil, kr, "pc_1", "rev_1", samlProbeEntityID, "https://idp.example.test/metadata", "", sealed)
	if err == nil {
		t.Fatal("TestConnection() with nil probe and metadata_url error = nil, want fail-closed error")
	}
	if !strings.Contains(err.Error(), "probe") {
		t.Fatalf("TestConnection() error = %v, want it to name the probe client", err)
	}
}

// TestTestConnectionUsesInjectedProbeClient proves the metadata fetch goes
// through the injected client.
func TestTestConnectionUsesInjectedProbeClient(t *testing.T) {
	t.Parallel()
	kr := testSAMLDBProviderKeyring(t)
	sealed := samlProbeSealedSecret(t, kr)
	transport := &samlProbeTransport{body: samlProbeMetadataXML(t)}
	probe := &http.Client{Transport: transport}

	result, err := TestConnection(context.Background(), probe, kr, "pc_1", "rev_1", samlProbeEntityID, "https://idp.example.test/metadata", "", sealed)
	if err != nil {
		t.Fatalf("TestConnection() error = %v", err)
	}
	if !result.OK {
		t.Fatalf("TestConnection() = %+v, want OK", result)
	}
	if transport.hits.Load() < 1 {
		t.Fatal("injected probe transport was never hit; metadata fetch must use the injected client")
	}
}

// TestTestConnectionInlineXMLWorksWithNilProbe proves inline metadata_xml
// validation is genuinely offline and is not blocked by a nil probe.
func TestTestConnectionInlineXMLWorksWithNilProbe(t *testing.T) {
	t.Parallel()
	kr := testSAMLDBProviderKeyring(t)
	sealed := samlProbeSealedSecret(t, kr)

	result, err := TestConnection(context.Background(), nil, kr, "pc_1", "rev_1", samlProbeEntityID, "", samlProbeMetadataXML(t), sealed)
	if err != nil {
		t.Fatalf("TestConnection() error = %v", err)
	}
	if !result.OK {
		t.Fatalf("TestConnection() = %+v, want OK for inline metadata_xml with nil probe", result)
	}
}
