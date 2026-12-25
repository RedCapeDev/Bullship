VERSION ?= $(shell git describe --tags --always --dirty)
IMAGE   ?= bullship:dev

CHART   := charts/bullship
KUBECONFORM ?= kubeconform

# bash with pipefail in the piped recipes: a failed "helm template" must fail the target.
SHELL := /bin/bash

.PHONY: web build test ui-test image run chart chart-e2e

# web builds the UI into web/dist, which the Go binary embeds.
web:
	cd web && npm ci && npm run build

# build makes ./bullship with the UI inside.
build: web
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.stamped=$(VERSION)" -o bullship ./cmd/bullship

test:
	go vet ./...
	go test -race -count=1 ./...

ui-test: build
	cd e2e && npm ci && npx playwright install --only-shell chromium && npm test

# image needs only Docker: Node and Go run inside the build.
image:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE) .

# run starts the image on http://localhost:8080 with the same hardening as the
# chart. Sign in with the token in .admin-token. Data stays in the volume
# bullship-data. Stop with Ctrl+C.
run: image .admin-token
	docker run --rm --name bullship-dev --read-only --cap-drop ALL --security-opt no-new-privileges \
		-p 127.0.0.1:8080:8080 -v bullship-data:/data \
		-v $(CURDIR)/.admin-token:/run/secrets/admin-token:ro \
		-e BULLSHIP_ADMIN_TOKEN_FILE=/run/secrets/admin-token $(IMAGE)

# chart lints the chart and checks every rendered object against the Kubernetes
# schemas. full-values.yaml turns every option on. HTTPRoute and ServiceMonitor
# are not core Kubernetes, so kubeconform has no schema for them and skips them.
chart:
	helm lint --strict $(CHART) -f $(CHART)/ci/default-values.yaml
	helm lint --strict $(CHART) -f $(CHART)/ci/full-values.yaml
	set -o pipefail; helm template bullship $(CHART) -f $(CHART)/ci/default-values.yaml | $(KUBECONFORM) -strict -summary
	set -o pipefail; helm template bullship $(CHART) -f $(CHART)/ci/full-values.yaml | $(KUBECONFORM) -strict -summary -ignore-missing-schemas

# chart-e2e installs the chart on a throwaway kind cluster with its own kubeconfig.
chart-e2e: image
	hack/chart-e2e.sh

# A local development token. It is in .gitignore.
.admin-token:
	openssl rand -hex 32 > $@
