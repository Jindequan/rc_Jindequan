# HTTP 通知服务

可靠的 HTTP 通知投递服务，支持异步处理、自动重试、状态追踪。

## 特性

- ✅ 异步处理，立即返回
- ✅ 持久化存储，防止丢失
- ✅ 自动重试（指数退避）
- ✅ 幂等键去重
- ✅ 多实例安全（FOR UPDATE SKIP LOCKED）
- ✅ 配置化管理外部 API

## 快速开始

### 使用 Docker Compose

```bash
# 启动服务
docker-compose up -d

# 查看日志
docker-compose logs -f notify

# 停止服务
docker-compose down
```

### 本地运行

```bash
# 1. 启动 PostgreSQL
docker run -d -p 5432:5432 \
  -e POSTGRES_DB=notify \
  -e POSTGRES_USER=notify \
  -e POSTGRES_PASSWORD=notify123 \
  postgres:15-alpine

# 2. 初始化数据库
psql -h localhost -U notify -d notify -f sql/schema.sql

# 3. 设置环境变量
cp .env.example .env
# 编辑 .env 文件

# 4. 运行
go run main.go
```

## API 使用

### 1. 创建配置

```sql
INSERT INTO notification_config (name, url, method, common_headers)
VALUES ('ads-callback', 'https://api.example.com/webhook', 'POST',
        '{"Content-Type": "application/json", "Authorization": "Bearer your-token"}');
```

### 2. 发送通知

```bash
curl -X POST http://localhost:8080/notifications \
  -H "Content-Type: application/json" \
  -d '{
    "config_name": "ads-callback",
    "idempotent_key": "order-123-paid",
    "body": {"user_id": "123", "amount": 100, "event": "payment_success"}
  }'
```

响应：
```json
{
  "task_id": 1,
  "status": "pending",
  "created_at": "2024-01-01T00:00:00Z"
}
```

### 3. 查询状态

```bash
curl http://localhost:8080/notifications/1
```

响应：
```json
{
  "id": 1,
  "config_id": 1,
  "status": "success",
  "response_code": 200,
  "response_body": "{\"status\":\"ok\"}",
  "retry_count": 0,
  "created_at": "2024-01-01T00:00:00Z",
  "sent_at": "2024-01-01T00:00:05Z",
  "completed_at": "2024-01-01T00:00:06Z"
}
```

## 配置说明

### 环境变量

| 变量 | 默认值 | 说明 |
|------|--------|------|
| SERVER_PORT | 8080 | HTTP 服务端口 |
| DATABASE_URL | - | PostgreSQL 连接字符串 |
| WORKER_INTERVAL | 10s | Worker 扫描间隔 |
| WORKER_BATCH_SIZE | 100 | 每次处理任务数 |
| WORKER_MAX_CONCURRENCY | 50 | 最大并发数 |

### Config 表字段

| 字段 | 说明 |
|------|------|
| name | 配置名称（业务唯一标识，创建后不可修改） |
| url | 目标 URL |
| method | HTTP 方法 |
| common_headers | 公共请求头（JSON 格式） |
| timeout | 超时时间（秒） |
| max_retries | 最大重试次数 |

## 重试策略

- **成功**: HTTP 2xx
- **不重试**: HTTP 4xx（除 429）
- **重试**: HTTP 429/5xx/网络错误/超时

重试间隔（指数退避）：
```
第 1 次: 1 分钟
第 2 次: 5 分钟
第 3 次: 15 分钟
第 4 次: 30 分钟
第 5-10 次: 每 60 分钟
```

## 任务状态

| 状态 | 说明 |
|------|------|
| pending | 待处理 |
| sending | 发送中 |
| success | 成功 |
| failed | 失败（不重试） |
| abandoned | 放弃（超过最大重试次数） |

## 健康检查

```bash
curl http://localhost:8080/health
```

---

## 测试

### 运行测试

```bash
# 单元测试
make test-unit

# 集成测试（需要先启动测试数据库）
make db-create
make test-integration

# 所有测试
make test-all

# 测试覆盖率
make test-coverage
```

### 测试覆盖

#### Repository 层 (15个测试)

| 测试 | 场景 |
|------|------|
| `CreateTask_Idempotent` | 幂等键去重 |
| `CreateTask_DifferentKeys` | 不同幂等键创建不同任务 |
| `CreateTask_NilIdempotentKey` | 空幂等键 |
| `FetchPendingTasks_Concurrency` | 并发安全性（SKIP LOCKED） |
| `FetchPendingTasks_RespectsTime` | 只获取到期的任务 |
| `FetchPendingTasks_Limit` | 批量限制 |
| `MarkSending` | 标记发送中 |
| `MarkSuccess` | 标记成功 |
| `MarkSuccess_TruncateBody` | 响应体截断 |
| `ScheduleRetry` | 调度重试 |
| `MarkAbandoned` | 标记放弃 |
| `GetConfigByName` | 根据名称获取配置 |
| `GetConfigByName_NotFound` | 配置不存在 |
| `GetConfigByName_Inactive` | 配置非活动 |
| `GetTaskByID` | 获取任务 |

#### Worker 层 (15个测试)

| 测试 | 场景 |
|------|------|
| `HandleResult_Success` | 成功响应 |
| `HandleResult_ClientError_NoRetry` | 4xx不重试 |
| `HandleResult_ClientError_AllCodes` | 所有4xx状态码 |
| `HandleResult_RateLimit_Retry` | 429限流重试 |
| `HandleResult_ServerError_Retry` | 5xx重试 |
| `HandleResult_NetworkError_Retry` | 网络错误重试 |
| `HandleResult_MaxRetries_Abandoned` | 达到最大重试次数 |
| `HandleResult_MaxRetries_Exceeded` | 超过最大重试次数 |
| `CalculateBackoff` | 指数退避算法 |
| `SendHTTP_Success` | HTTP请求成功 |
| `SendHTTP_Timeout` | 超时 |
| `SendHTTP_ConnectionError` | 连接错误 |
| `SendHTTP_GetMethod` | GET请求 |
| `SendHTTP_PutMethod` | PUT请求 |
| `ProcessTask` | 完整任务处理流程 |

#### API 层 (14个测试)

| 测试 | 场景 |
|------|------|
| `CreateNotification_Success` | 成功创建通知 |
| `CreateNotification_Idempotent` | 幂等性 |
| `CreateNotification_MissingConfigName` | 缺少config_name |
| `CreateNotification_ConfigNotFound` | 配置不存在 |
| `CreateNotification_ConfigInactive` | 配置非活动 |
| `CreateNotification_InvalidJSON` | 无效JSON |
| `CreateNotification_NoBody` | 空请求体 |
| `CreateNotification_HeadersMerge` | 请求头合并 |
| `CreateNotification_NoIdempotentKey` | 无幂等键 |
| `CreateNotification_DifferentConfigs` | 不同配置 |
| `GetNotification_Success` | 获取通知成功 |
| `GetNotification_NotFound` | 通知不存在 |
| `GetNotification_InvalidID` | 无效ID |
| `GetNotification_AllStatuses` | 各种状态 |
| `HealthCheck` | 健康检查 |

#### 集成测试 (7个)

| 测试 | 场景 |
|------|------|
| `E2E_Success` | 端到端成功流程（模拟外部API） |
| `E2E_RetrySuccess` | 重试后成功 |
| `E2E_ClientError_NoRetry` | 4xx不重试 |
| `E2E_MaxRetries` | 达到最大重试次数 |
| `E2E_NetworkError` | 网络错误 |
| `E2E_IdempotentKey` | 幂等键生效 |
| `E2E_ConcurrentTasks` | 并发任务处理 |

#### 测试覆盖统计

```
总计: 51 个测试用例

├── Repository: 15 个
├── Worker:     15 个
├── API:        14 个
└── 集成:        7 个
```

覆盖场景：
- ✅ 幂等性
- ✅ 并发安全
- ✅ 各种HTTP状态码处理
- ✅ 重试逻辑
- ✅ 网络错误
- ✅ 超时
- ✅ 配置不存在/非活动
- ✅ 请求头合并
- ✅ 参数校验
- ✅ 响应体截断
- ✅ 指数退避算法

---

## 项目结构

```
.
├── main.go              # 入口
├── api/                 # HTTP handlers
├── worker/              # 投递 worker
├── repository/          # 数据库操作
├── models/              # 数据模型
├── errors/              # 错误定义
├── config/              # 配置加载
├── sql/                 # 数据库 schema
├── Dockerfile
├── docker-compose.yml
└── README.md
```
