IMAGE     ?= forum:latest
CONTAINER ?= forum
PORT      ?= 4000

.PHONY: build run up down logs clean test

## build: build the Docker image
build:
	docker image build -t $(IMAGE) .

## run: run the forum in the foreground on https://localhost:$(PORT)
run: build
	docker container run --rm --name $(CONTAINER) -p $(PORT):4000 -v forum-data:/data -v forum-uploads:/app/uploads $(IMAGE)

## up: build and start the forum in the background
up: build
	docker container run -d --name $(CONTAINER) -p $(PORT):4000 -v forum-data:/data -v forum-uploads:/app/uploads $(IMAGE)
	@echo "Forum is running on https://localhost:$(PORT) (self-signed certificate)"

## logs: follow the container logs
logs:
	docker container logs -f $(CONTAINER)

## down: stop and remove the container (data volumes are kept)
down:
	-docker container rm -f $(CONTAINER)

## clean: remove the container, the image, dangling build layers and the data volumes
clean: down
	-docker image rm $(IMAGE)
	-docker image prune -f
	-docker volume rm forum-data forum-uploads

## test: run the Go tests (with full-text search, and once without it)
test:
	CGO_ENABLED=1 go test -tags sqlite_fts5 ./...
	CGO_ENABLED=1 go test ./database/
