module github.com/EdiFabric/edifabric-go-bindings/scripts/smoke-test

go 1.25.0

require (
	github.com/EdiFabric/edifabric-go-bindings/native/v2 v2.0.0
	github.com/EdiFabric/edifabric-go-bindings/v2 v2.0.0
)

require github.com/ebitengine/purego v0.11.1 // indirect

replace (
	github.com/EdiFabric/edifabric-go-bindings/native/v2 => ../../native
	github.com/EdiFabric/edifabric-go-bindings/v2 => ../../
)
