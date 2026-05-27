.PHONY: help build up down logs clean push-registry

help: ## Show this help message
	@echo 'Usage: make [target]'
	@echo ''
	@echo 'Available targets:'
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z_-]+:.*?## / {printf "  %-15s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build all Docker images
	docker-compose -f ./docker-compose-dev.yml build

up: ## Start all services (rebuilds image so code changes take effect)
	docker-compose -f ./docker-compose-dev.yml up -d --build

down: ## Stop all services
	docker-compose -f ./docker-compose-dev.yml down

logs: ## View logs from all services
	docker-compose -f ./docker-compose-dev.yml logs -f

clean: ## Stop and remove all containers, networks, and volumes
	docker-compose -f ./docker-compose-dev.yml down -v --rmi all

push-registry: ## Build and push linux/amd64 image to registry
	@echo "Reading version from version.json..."
	$(eval VERSION := $(shell cat version.json | grep -o '"version": *"[^"]*"' | cut -d'"' -f4))
	@echo "Building and pushing linux/amd64 production image $(VERSION)..."
	docker buildx build \
		--platform linux/amd64 \
		-t registry.home.tanerius.com/file_share:$(VERSION) \
		-t registry.home.tanerius.com/file_share:latest \
		--push \
		.
	@echo "Successfully pushed version $(VERSION) and latest to registry"
