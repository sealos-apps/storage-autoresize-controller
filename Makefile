IMAGE ?= storage-autoresize-controller:dev
GO ?= go
.PHONY: verify test test-race build deploy-verify prepare-cluster-image
verify:
	@test -z "$$($(GO) fmt ./...)"
	$(GO) vet ./...
	$(GO) test ./...
	$(GO) build ./cmd/storage-autoresize-controller
	@rm -f storage-autoresize-controller
test:
	$(GO) test ./...
test-race:
	$(GO) test -race ./...
build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags='-s -w' -o bin/storage-autoresize-controller ./cmd/storage-autoresize-controller
deploy-verify:
	helm lint deploy/charts/storage-autoresize-controller
	bash -n deploy/entrypoint.sh
	python3 deploy/render.py prepare --config deploy/config.example.json --image $(IMAGE)
	python3 -m py_compile deploy/render.py
	@git diff --check
prepare-cluster-image:
	python3 deploy/render.py prepare --config deploy/config.example.json --image $(IMAGE)

test-integration:
	@test -n "$(KUBECONFIG)" && test -f "$(KUBECONFIG)" || { echo 'Provide KUBECONFIG=/absolute/path to an explicit test cluster config'; exit 1; }
	@test -f .local/integration.py || { echo 'Local-only integration harness .local/integration.py is missing'; exit 1; }
	KUBECONFIG="$(KUBECONFIG)" python3 .local/integration.py
