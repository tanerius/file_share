.PHONY: help build up down logs clean push-registry

help: ## Show this help message
	@echo 'Usage: make [target]'
	@echo ''
	@echo 'Available targets:'
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z_-]+:.*?## / {printf "  %-15s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build all Docker images
	docker-compose -f ./docker-compose-dev.yml build

up: ## Start all services
	docker-compose -f ./docker-compose-dev.yml up -d

down: ## Stop all services
	docker-compose -f ./docker-compose-dev.yml down

logs: ## View logs from all services
	docker-compose -f ./docker-compose-dev.yml logs -f

clean: ## Stop and remove all containers, networks, and volumes
	docker-compose -f ./docker-compose-dev.yml down -v --rmi all

push-registry: ## Tag and push images to registry
	@echo "Reading version from version.json..."
	$(eval VERSION := $(shell cat version.json | grep -o '"version": *"[^"]*"' | cut -d'"' -f4))
	@echo "Building images..."
	docker-compose -f ./docker-compose.yml build
	@echo "Tagging images with version $(VERSION)..."
	docker tag file_share:latest registry.home.tanerius.com/file_share:$(VERSION)
	docker tag file_share:latest registry.home.tanerius.com/file_share:latest
	@echo "Pushing images to registry..."
	docker push registry.home.tanerius.com/file_share:$(VERSION)
	docker push registry.home.tanerius.com/file_share:latest
	@echo "Successfully pushed version $(VERSION) and latest to registry"
