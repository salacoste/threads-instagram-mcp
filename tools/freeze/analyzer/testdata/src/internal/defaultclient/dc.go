package defaultclient

import "net/http"

func A() { _, _ = http.Get("http://example.test/") } // want `frozen-analyzer: http.DefaultClient`

func B() { _, _ = http.Post("http://example.test/", "text/plain", nil) } // want `frozen-analyzer: http.DefaultClient`

func C() { _, _ = http.Head("http://example.test/") } // want `frozen-analyzer: http.DefaultClient`

func D() *http.Client { return http.DefaultClient } // want `frozen-analyzer: http.DefaultClient`

func E(rt http.RoundTripper) *http.Client { return &http.Client{Transport: rt} }
