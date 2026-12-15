package backend

import "testing"

func TestControlIPHealthPartialIsExplicit(t *testing.T) {
	result := buildProxyIPHealthResult("fixture", map[string]interface{}{"ip": "216.175.194.70", "country": "US", "_partial": true, "_warning": "risk score unavailable", "_source": "ipwho.is"}, nil)
	if !result.Ok || !result.Partial || result.Warning == "" || result.Source != "ipwho.is" {
		t.Fatalf("partial result lost source/quality information: %+v", result)
	}
}
