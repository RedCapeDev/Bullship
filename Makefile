VERSION ?= $(shell git describe --tags --always --dirty)
IMAGE   ?= bullship:dev

.PHONY: web build test image run

# web builds the UI into web/dist, which the Go binary embeds.
web:
	cd web && npm ci && npm run build

# build makes ./bullship with the UI inside.
build: web
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.stamped=$(VERSION)" -o bullship .

test:
	go vet ./...
	go test -race -count=1 ./...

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

# A local development token. It is in .gitignore.
.admin-token:
	openssl rand -hex 32 > $@
