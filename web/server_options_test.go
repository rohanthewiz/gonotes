package web

import "testing"

// N-070: the body cap and TLS come from the environment.
func TestServerOptionsFromEnvironment(t *testing.T) {
	t.Setenv(MaxBodyMBEnv, "")
	t.Setenv(TLSCertEnv, "")
	t.Setenv(TLSKeyEnv, "")
	if o := ServerOptions("8444"); o.MaxRequestBodySize != defaultMaxBodyMB<<20 || o.TLS.UseTLS {
		t.Errorf("defaults: cap %d, TLS %v", o.MaxRequestBodySize, o.TLS.UseTLS)
	}

	t.Setenv(MaxBodyMBEnv, "8")
	if o := ServerOptions("8444"); o.MaxRequestBodySize != 8<<20 {
		t.Errorf("cap with %s=8: %d", MaxBodyMBEnv, o.MaxRequestBodySize)
	}
	t.Setenv(MaxBodyMBEnv, "lots")
	if o := ServerOptions("8444"); o.MaxRequestBodySize != defaultMaxBodyMB<<20 {
		t.Errorf("an invalid cap was not ignored: %d", o.MaxRequestBodySize)
	}

	t.Setenv(TLSCertEnv, "/etc/cert.pem")
	if o := ServerOptions("8444"); o.TLS.UseTLS {
		t.Error("TLS on with a certificate and no key")
	}
	t.Setenv(TLSKeyEnv, "/etc/key.pem")
	o := ServerOptions("8444")
	if !o.TLS.UseTLS || o.TLS.TLSAddr != ":8444" || o.TLS.CertFile != "/etc/cert.pem" || o.TLS.KeyFile != "/etc/key.pem" {
		t.Errorf("TLS options = %+v", o.TLS)
	}
}
