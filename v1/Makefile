.PHONY: test test-unit test-integration test-all test-coverage docker-test docker-test-unit docker-test-integration
.PHONY: docker-up docker-down docker-logs docker-build db-create db-migrate run

# 测试数据库配置
TEST_DB_URL = postgres://notify:notify123@localhost:5432/notify_test?sslmode=disable

## ==================== 本地测试（需要安装 Go） ====================
test: test-unit
	@echo "Running unit tests..."
	@go test -v -short ./...

test-unit:
	@echo "Running unit tests..."
	@go test -v -short ./repository ./worker ./api

test-integration:
	@echo "Running integration tests..."
	@go test -v -timeout 5m ./integration

test-all:
	@echo "Running all tests..."
	@go test -v -timeout 5m ./...

test-coverage:
	@echo "Running tests with coverage..."
	@go test -v -coverprofile=coverage.out -covermode=atomic ./...
	@go tool cover -html=coverage.out -o coverage.html
	@echo "Coverage report generated: coverage.html"

## ==================== Docker 测试（不需要安装 Go） ====================
docker-test:
	@echo "Running all tests in Docker..."
	@docker-compose -f docker-compose.test.yml run --rm test-runner

docker-test-unit:
	@echo "Running unit tests in Docker..."
	@docker-compose -f docker-compose.test.yml run --rm test-runner go test -v -short ./repository ./worker ./api

docker-test-integration:
	@echo "Running integration tests in Docker..."
	@docker-compose -f docker-compose.test.yml run --rm test-runner go test -v -timeout 5m ./integration

docker-test-coverage:
	@echo "Running tests with coverage in Docker..."
	@docker-compose -f docker-compose.test.yml run --rm test-runner sh -c "go test -coverprofile=coverage.out -covermode=atomic ./... && go tool cover -html=coverage.out -o coverage.html"

docker-test-clean:
	@echo "Cleaning test containers..."
	@docker-compose -f docker-compose.test.yml down -v

## ==================== Docker 服务 ====================
docker-up:
	@echo "Starting services..."
	@docker-compose up -d

docker-down:
	@echo "Stopping services..."
	@docker-compose down

docker-logs:
	@echo "Showing logs..."
	@docker-compose logs -f

docker-build:
	@echo "Building Docker image..."
	@docker-compose build

## ==================== 数据库 ====================
db-create:
	@echo "Creating test database..."
	@docker exec -i api-notify-db-1 psql -U notify -c "DROP DATABASE IF EXISTS notify_test;" 2>/dev/null || true
	@docker exec -i api-notify-db-1 psql -U notify -c "CREATE DATABASE notify_test;" || echo "Note: Create test database first with 'docker-compose up -d'"

db-migrate:
	@echo "Running migrations..."
	@docker exec -i api-notify-db-1 psql -U notify -d notify < sql/schema.sql

db-test-migrate:
	@echo "Running test migrations..."
	@docker exec -i api-notify-db-1 psql -U notify -d notify_test < sql/schema.sql

## ==================== 运行服务 ====================
run:
	@echo "Running service..."
	@go run main.go

run-dev:
	@echo "Running service with hot reload..."
	@air

## ==================== 依赖管理 ====================
deps:
	@echo "Installing dependencies..."
	@go mod download
	@go mod tidy

## ==================== 代码质量 ====================
fmt:
	@echo "Formatting code..."
	@go fmt ./...

vet:
	@echo "Running go vet..."
	@go vet ./...

lint:
	@echo "Running linter..."
	@golangci-lint run

## ==================== 帮助 ====================
help:
	@echo "Available targets:"
	@echo ""
	@echo "  本地测试（需要安装 Go）:"
	@echo "    test              - Run unit tests"
	@echo "    test-unit         - Run unit tests only"
	@echo "    test-integration  - Run integration tests"
	@echo "    test-all          - Run all tests"
	@echo "    test-coverage     - Run tests with coverage"
	@echo ""
	@echo "  Docker 测试（不需要安装 Go）:"
	@echo "    docker-test               - Run all tests in Docker"
	@echo "    docker-test-unit          - Run unit tests in Docker"
	@echo "    docker-test-integration   - Run integration tests in Docker"
	@echo "    docker-test-coverage      - Run tests with coverage in Docker"
	@echo "    docker-test-clean         - Clean test containers"
	@echo ""
	@echo "  Docker 服务:"
	@echo "    docker-up         - Start services"
	@echo "    docker-down       - Stop services"
	@echo "    docker-logs       - Show logs"
	@echo "    docker-build      - Build image"
	@echo ""
	@echo "  数据库:"
	@echo "    db-create         - Create test database"
	@echo "    db-migrate        - Run migrations"
	@echo ""
	@echo "  其他:"
	@echo "    run               - Run the service"
	@echo "    deps              - Install dependencies"
	@echo "    fmt               - Format code"
	@echo "    vet               - Run go vet"
