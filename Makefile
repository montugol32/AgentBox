.PHONY: check check-go check-ts image server demo-c

check: check-go check-ts

check-go:
	go test -mod=vendor -race -timeout 60s ./...

check-ts:
	npm --prefix agent/pi-runner run check
	npm --prefix agent/pi-runner test

image:
	docker build -t agentbox-c:dev images/c

server:
	go run -mod=vendor ./cmd/agentbox-server

demo-c:
	curl -fsS http://127.0.0.1:8080/healthz > /dev/null
	npm --prefix agent/pi-runner run c-candidate:demo
	