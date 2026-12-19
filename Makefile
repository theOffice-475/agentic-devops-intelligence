.PHONY: test test-backend test-ai test-demo test-web test-backup test-integration test-load web-dev compose-up compose-down k8s-build k8s-render k8s-render-ghcr k8s-render-ha

PYTHON ?= python3.12

test: test-backend test-ai test-demo test-web test-backup

test-backend:
	cd backend && go test ./...

test-ai:
	cd ai-runtime && $(PYTHON) -m pytest

test-demo:
	cd demo-services && $(PYTHON) -m unittest discover -s tests -v

test-web:
	cd web && npm run lint
	cd web && npm run build

test-backup:
	bash tests/backup/test_backup.sh

test-integration:
	bash tests/integration/compose-smoke.sh

test-load:
	$(PYTHON) tests/load/local_health_load.py

web-dev:
	cd web && npm run dev -- --host 0.0.0.0

compose-up:
	docker compose -f deploy/compose/docker-compose.yml up --build

compose-down:
	docker compose -f deploy/compose/docker-compose.yml down

k8s-build:
	docker build -t project-one-api:latest backend
	docker build -t project-one-ai-runtime:latest ai-runtime
	docker build -t project-one-web:latest web
	docker build -t project-one-demo-services:latest demo-services
	docker build -t project-one-backup:latest deploy/backup

k8s-render:
	@kubectl kustomize deploy

k8s-render-ghcr:
	@kubectl kustomize deploy/ghcr --load-restrictor LoadRestrictionsNone

k8s-render-ha:
	@kubectl kustomize deploy/ha --load-restrictor LoadRestrictionsNone
