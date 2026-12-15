# 10. Cấu trúc repo & hướng dẫn phát triển (Bước 1–2)

Một Go module duy nhất (`smartfactory`, Go ≥ 1.23). Chỉ tạo thư mục khi tới phase cần dùng — không có package rỗng.

```text
cmd/                         # 1 thư mục = 1 binary = 1 image Docker
  core-api/                  # REST API + registry (:8080)
  safety-supervisor/         # E-Stop fast path
  spatial-engine/            # Spatial Engine: PostgreSQL map_db + Affine + SafeArea (:8081)
  adapter-virtual-shuttle/   # shuttle ảo (mẫu cho adapter xe tự hành)
  adapter-asrs-gantry/       # adapter Siemens S7 DB999 (AS/RS Gantry Crane)
internal/                    # code riêng của platform (không import từ ngoài)
  api/  registry/  safety/  spatial/  # lõi platform (sau này thêm traffic/, workflow/)
  platform/{config,health}/  # hạ tầng chung
  adapters/                  # tách riêng từng thiết bị / hãng (1 thư mục = 1 driver)
    asrs/                    # driver + codec DB999 cho AS/RS Gantry S7
pkg/                         # thư viện dùng chung — THUẦN giao thức & SDK
  canonical/                 # message + topic chuẩn (factory/v1/{site}/{zone}/{class}/{id}/{kind})
  bus/{membus,mqttbus}/      # Bus interface; in-memory (test) | EMQX (thật)
  adaptersdk/                # THUẦN SDK: Adapter interface + Runner (không chứa simulator)
simulators/                  # toàn bộ giả lập thiết bị (1 thư mục = 1 thiết bị ảo)
  shuttle/                   # xe Shuttle ảo (Goroutine)
  asrs-plc/                  # tủ PLC Siemens S7 DB999 ảo (go.mod riêng, Web UI :8090, S7 :1102)
web/ops-console/             # giao diện 2D React + TypeScript + PixiJS (:3000 Docker / :5173 dev)
test/{testutil,e2e,integration}/
deploy/                      # docker-compose.yml, Dockerfile, postgres/init, .env.example
scripts/env.ps1              # đặt cache Go/data sang ổ E:
```

## Chạy
```powershell
. .\scripts\env.ps1                 # cache -> E:
go test ./...                       # unit + e2e (không cần Docker)
Copy-Item deploy\.env.example deploy\.env   # sửa mật khẩu
docker compose -f deploy/docker-compose.yml --env-file deploy/.env up -d            # hạ tầng
docker compose -f deploy/docker-compose.yml --env-file deploy/.env --profile apps up -d --build
go test -tags integration ./test/integration/...   # cần EMQX đang chạy
```
API thử: `GET :8080/api/v1/devices`, `POST :8080/api/v1/devices/SHUTTLE_001/commands`, `POST :8080/api/v1/zones/ZONE_A/estop`.

## Thêm phần mới (quy ước)
| Phase | Thư mục sẽ thêm |
| :-- | :-- |
| Adapter thật mới (Megvii, VDA 5050, Elevator...) | `internal/adapters/<tên>/` + `cmd/adapter-<tên>/` (dùng `pkg/adaptersdk`) |
| Thiết bị ảo mới | `simulators/<tên>/` (Goroutine hoặc module độc lập nếu nhiều dependency) |
| Spatial Engine (Bước 3) | `internal/spatial/` + `cmd/spatial-engine/` |
| Traffic Engine (Bước 4) | `internal/traffic/` + `cmd/traffic-engine/` |
| Workflow/CEL (Bước 5) | `internal/workflow/` + `cmd/workflow-worker/` |
| Web (Bước 2–3) | `web/ops-console/` (React + PixiJS) |

Mỗi phần mới phải kèm test cùng thư mục + 1 kịch bản trong `test/e2e`.
