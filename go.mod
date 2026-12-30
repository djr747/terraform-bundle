module github.com/djr747/terraform-bundle

go 1.27.5

require (
	github.com/hashicorp/go-version v1.9.0
	github.com/hashicorp/hcl/v2 v2.26.0
	github.com/zclconf/go-cty v1.20.1
)

require (
	github.com/agext/levenshtein v1.2.3 // indirect
	github.com/apparentlymart/go-textseg/v15 v15.0.0 // indirect
	github.com/apparentlymart/go-textseg/v17 v17.0.1 // indirect
	github.com/go-test/deep v1.2.0 // indirect
	github.com/google/go-cmp v0.7.0 // indirect
	github.com/mitchellh/go-wordwrap v1.0.1 // indirect
	golang.org/x/mod v0.44.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	golang.org/x/tools v0.54.0 // indirect
)

// x/tools still selects a Goldmark version affected by CVE-2026-5160.
replace github.com/yuin/goldmark v1.4.13 => github.com/yuin/goldmark v1.8.8

// Keep go-cty's test dependency on the latest MessagePack v5 release.
replace github.com/vmihailenco/msgpack/v5 v5.3.5 => github.com/vmihailenco/msgpack/v5 v5.4.1
