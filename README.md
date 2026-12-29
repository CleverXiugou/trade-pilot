# TradePilot 商流智台

TradePilot 是一个用 Go 实现的多租户订单、库存与采购后台。员工可以手工录单或批量导入渠道订单，管理员可以创建采购单并分批收货。后台生成发货通知和超时提醒。

## 本地运行

需要 Go 1.25 或更新版本，以及支持 Docker Compose 的 Docker 环境。以下命令在 PowerShell 中运行。

```powershell
docker compose up -d --wait
if (-not (Test-Path config.yaml)) { Copy-Item config.example.yaml config.yaml }
$env:DEMO_PASSWORD = "Pilot-Local-2026"
go run ./cmd/tradepilot seed-demo
Remove-Item Env:DEMO_PASSWORD
$env:PLATFORM_ADMIN_PASSWORD = Read-Host "设置平台管理员密码" -MaskInput
go run ./cmd/tradepilot bootstrap-admin
Remove-Item Env:PLATFORM_ADMIN_PASSWORD
go run ./cmd/tradepilot
```

首次配置后，日常启动只需在项目根目录执行 `go run ./cmd/tradepilot`（若 PostgreSQL 或 Redis 尚未启动，先执行 `docker compose up -d --wait`）。无需重复初始化账号或配置环境变量。

应用默认从当前工作目录读取 `config.yaml`，其中统一管理 HTTP 地址、PostgreSQL、Redis、导单 worker、提醒间隔和 Agent 设置。配置优先级为：**非空环境变量 > YAML 配置 > 程序默认值**。原有 `DATABASE_URL`、`REDIS_URL` 等环境变量仍然可用，方便容器部署与临时覆盖；如不需要覆盖，清除对应环境变量即可。也可设置 `TRADEPILOT_CONFIG` 指定其他配置文件路径，显式指定的文件不存在时会报错。

`config.example.yaml` 是可提交的配置模板，实际的 `config.yaml` 已加入 `.gitignore`。Agent API Key 和初始化密码只填入本地配置或用环境变量提供，不应提交到 Git。程序不会自动把 Compose 的环境变量传递到 Go 进程。

打开 [TradePilot](http://127.0.0.1:8080/)，输入邮箱和密码，系统会按账号角色进入商家工作台或平台控制台。也可以用 [Swagger UI](http://127.0.0.1:8080/docs) 直接调用 API。

| 商家 | 管理员 | 员工 |
| --- | --- | --- |
| 果园商家 `orchard` | `admin@orchard.example` | `staff@orchard.example` |
| 港湾商家 `harbor` | `admin@harbor.example` | `staff@harbor.example` |

表中的商家账号使用第一次创建时设置的 `DEMO_PASSWORD`。平台管理员用 `bootstrap-admin` 初始化，重复运行会保留已有账号的密码。新设密码长度为 6–18 个字符，已有账号仍可用原密码登录。如果本机已有 Compose 数据卷，在启动新版 Go 服务前运行下列命令，保留已有账号、订单和库存。原有邮箱如果在多家店铺重复，先处理重复账号，再应用第四个迁移。

```powershell
docker compose exec -T postgres psql -U tradepilot -d tradepilot -v ON_ERROR_STOP=1 -f /docker-entrypoint-initdb.d/02-shipments.sql
docker compose exec -T postgres psql -U tradepilot -d tradepilot -v ON_ERROR_STOP=1 -f /docker-entrypoint-initdb.d/03-operations.sql
docker compose exec -T postgres psql -U tradepilot -d tradepilot -v ON_ERROR_STOP=1 -f /docker-entrypoint-initdb.d/04-accounts.sql
docker compose exec -T postgres psql -U tradepilot -d tradepilot -v ON_ERROR_STOP=1 -f /docker-entrypoint-initdb.d/05-shop-team.sql
docker compose exec -T postgres psql -U tradepilot -d tradepilot -v ON_ERROR_STOP=1 -f /docker-entrypoint-initdb.d/06-catalog-lifecycle.sql
Get-Content -Raw -Encoding utf8 db/007_batch_operations.sql | docker compose exec -T postgres psql -U tradepilot -d tradepilot -v ON_ERROR_STOP=1
Get-Content -Raw -Encoding utf8 db/008_order_item_prices.sql | docker compose exec -T postgres psql -U tradepilot -d tradepilot -v ON_ERROR_STOP=1
```

## 商家入驻与员工管理

1. 在登录页点「注册店铺」，填写店铺名称、管理员邮箱和密码。店铺与首位管理员在同一个事务内创建。
2. 在「员工管理」点「邀请员工」，填写姓名和邮箱，再生成并复制链接。员工打开链接后为自己的账号设定密码。链接 24 小时内只能使用一次，再次生成会替换此前链接。员工列表支持按姓名或邮箱搜索，也可以修改已有员工的姓名。
3. 从商家后台退出后，使用平台管理员邮箱登录。可以搜索店铺和账号、启用或停用店铺及其账号，并查看操作日志。启用中的店铺须保留至少一位启用的管理员。
4. 停用店铺或账号会撤销其会话，重新启用后需要再次登录。商家和平台账号通过各自的权限中间件访问对应后台。
5. 店铺管理员可在「店铺设置」修改本店名称、联系电话和地址。删除员工前先停用账号。删除会移除可登录账号并保留审计记录，同一邮箱以后可以重新邀请。

页面设计参考了 Damir Sokolovsky 的 [Unslop](https://github.com/heydamir/unslop)。

## 手动演示

1. 用果园商家的管理员登录。在「商品与库存」点「新增商品」，填写「挂耳咖啡」、商品编码 `COFFEE-01`、单价 19.90 元、初始库存 10 件和安全库存 8 件。之后可在商品列表的「调整库存」操作中登记。
2. 切换到果园商家的员工，录一单 3 件。到「商品与库存」查看可用库存 7 件和扣减流水。
3. 取消这笔待发货订单，库存回到 10 件。再录一笔 3 件的订单并发货，库存保持 7 件。「发货通知」中稍后会出现该订单的通知。
4. 切换到港湾商家，检查商品、订单和通知列表。它们只包含港湾商家的记录。

管理员和员工都可以录单、看库存、发货和取消待发货订单。库存调整和商品维护由管理员执行。下单 API 的 `Idempotency-Key` 按商家隔离。网络结果不明时，页面对同一录单内容重试会复用原来的键。

在「商品与库存」可以按名称、编码和状态搜索。管理员可编辑商品名称、单价和安全库存。仅库存为零且无订单、采购或库存流水的编码可修改或删除。有业务历史的编码可停用，停用后仍能查到历史订单和流水，也可处理已有订单，但手工录单和批量导单都无法用它创建新订单。改价只影响之后创建的订单。

## 批量导单与采购

1. 在「订单管理」点击「批量导入」，下载 CSV 示例，把商品编码改成本店的编码，保留表头 `sku_code`。支持 UTF-8 和中文 Excel 导出的 GBK 编码。可以选择同一来源渠道的多份 CSV，一次提交。对于初始库存 10 件的商品，可以把两笔订单的数量改成 2 和 15，制造一笔库存不足。
2. 每份 CSV 各建一个导入批次。文件接收后进入「导入记录」，可查看本次上传的总进度、成功和失败的订单数，以及浏览器观测到的耗时。提交失败的文件可单独重试。相同外部订单号的多行商品明细归为一笔订单。同一个商家在同一渠道重复导入相同的外部订单时，库存只扣一次。
3. 用管理员进入「采购补货」，针对缺货商品建采购单，例如订购 12 件，先收 5 件，再收 7 件。在「商品与库存」可看到两次入库流水和收货编号。
4. 回到原来的批次点「重试失败订单」。系统将失败订单重新排队，已成功的订单仍保留原处理结果。

旧版四列 CSV 可以继续使用。新版模板的 `product_name` 和 `unit_price` 可留空，商品仍按 `sku_code` 匹配。`unit_price` 填实际成交单价（元，最多两位小数），留空时用处理订单时的店内标价。同一订单里商品编码和成交单价都相同的明细会合并，不同成交价分开记录。每笔订单合并后最多 50 条明细，每个文件最多 1000 行商品明细。

待发货订单超过 24 小时会出现在「发货通知」的超时提醒区。要快速演示，可在启动前设置 `$env:SHIPMENT_REMINDER_AFTER = "15s"` 和 `$env:SHIPMENT_REMINDER_INTERVAL = "2s"`，再录一笔保持待发货的订单。扫描只生成提醒，订单状态仍由员工处理。

`IMPORT_WORKERS` 可设为 1 至 16，默认 4。每次领取最多 100 笔订单，按店铺批量写入。每个批次内，相同商品的扣减合并成一次库存更新，订单明细和库存流水逐单保存。批量事务与已有订单冲突或遇到业务校验失败时，逐笔处理以保留每笔订单的结果。对比不同 worker 数时，使用同规模、不同外部订单编号的文件，并控制初始库存和商品分布。

本地可设置 `IMPORT_REDIS_RESERVATIONS=true` 并配置 `REDIS_URL`，对比批量写入前加一层短时库存预占的表现。PostgreSQL 提交后订单才算导入成功。Redis 暂时不可用或预占未获准时，库存由 PostgreSQL 按当前数据校验。

## 批量操作 API

- `POST /api/v1/skus/batch-adjustments`：管理员专用，携带 `Idempotency-Key` 请求头。请求示例：`{"reason":"盘点修正","items":[{"sku_id":1,"delta":5},{"sku_id":2,"delta":-2}]}`。单次最多 50 个不同 SKU，整体提交或回滚；成功返回 `items`，每项包含 `sku_id`、`delta` 和调整后 `stock`。重试同一逻辑请求时复用原幂等键。
- `POST /api/v1/notifications/batch`：商家管理员和员工可用。请求示例：`{"order_ids":[1,2]}`。单次最多 50 个不同的已发货订单，返回 HTTP 202 及每项 `queued` 或 `already_recorded`。仅对缺失通知的订单重新排队，复用现有异步机制，不重复生成已存在的通知，不代表短信、邮件等外部渠道已发送。

以上接口仅操作当前商家的记录，前端可按需接入。已有数据库需要先应用第七个迁移，保留现有数据卷。

## 后端流程

- [登录和角色校验](internal/httpapi/router.go) 用 Gin 中间件获取登录员工的商家和角色。
- [订单事务](internal/store/orders.go) 处理幂等录单、库存与流水更新、状态流转。发货状态和待发送事件写在同一个事务中。
- [异步发货通知](internal/shipment/worker.go) 将待发送事件投递到 Redis Streams。拉取协程把消息放到有上限的 channel，四个 worker 并发写通知。写入后确认消息。消费进程中断时，其他 worker 可以领取超时未确认的消息。
- [通知持久化](internal/store/shipments.go) 用事件 ID 作为通知主键，重复投递会得到同一条通知。通知查询经由事件表限定商家范围。
- [批量导单](internal/operations/imports.go) 通过 channel 把已领取的任务交给空闲的 worker。任务领取带超时租约，处理进程退出后可以重新领取。
- [采购收货](internal/store/purchases.go) 在同一事务内更新采购明细、库存和流水。每次收货使用独立的幂等键。
- [提醒扫描](internal/operations/reminders.go) 用 ticker 定期扫描超时订单，以数据库唯一约束保证同一笔订单只生成一条提醒。

Redis 短暂不可用时，发货事件保存在 PostgreSQL 等待投递。Redis Streams 未确认的消息会在空闲至少 30 秒后重新领取。Compose 为 Redis 开启 AOF 持久化。运营 Agent 原型保留在代码中，商家后台的演示流程使用传统业务接口。

## 自动验证

```powershell
go vet ./...
$env:TRADEPILOT_TEST_DATABASE_URL = "postgres://tradepilot:tradepilot@127.0.0.1:5432/tradepilot?sslmode=disable"
$env:TRADEPILOT_TEST_REDIS_URL = "redis://127.0.0.1:6379/0"
go test -count=1 ./...
```

集成测试在 PostgreSQL 中创建独立 schema，并在 Redis 中使用单独的测试消息流。覆盖并发扣库存、重复下单与取消、多 SKU 事务回滚、角色权限、租户隔离、CSV 重传去重、分批收货与超收回滚、补货后重试导单、超时提醒去重，以及 Redis 恢复后的通知补发。
