# 11. Đặc Tả Bản Đồ 3 Tầng, An Toàn Vùng & Atomic Publish (v2.1)

> **Trạng thái tài liệu:** `PROPOSED v2.1 — CHỜ DUYỆT TRƯỚC KHI SỬA CODE`  
> **Phạm vi:** Đặc tả lõi không gian `Spatial Engine` (Bước 3): mô hình bản đồ 3 tầng (`site_maps` + `warehouse_maps`), hệ tọa độ `Warehouse Frame`, hiệu chuẩn Affine ($\ge 4$ điểm mốc, lưu trực tiếp ma trận 6 tham số), ma trận cưỡng chế vùng an toàn (kể cả `siteZones[]` 2 chiều), cơ chế `Drain Barrier` với bên phát lệnh, và `Validate + Drain + Publish/Rollback` nguyên tử trong PostgreSQL.  
> **Tài liệu tách riêng cho đội WMS:** API nhiệm vụ Nhập/Xuất/Chuyển kho, đồng bộ trạng thái vị trí và vòng đời phiếu xem tại [12-wms-task-and-inventory-sync-api.md](./12-wms-task-and-inventory-sync-api.md).

---

## 1. Các Quyết Định Kiến Trúc Đã Chốt

| # | Quyết định | Lý do kỹ thuật & vận hành |
| :-: | :--- | :--- |
| **1** | **Đổi định danh đoạn 2 MQTT & `DeviceRef`: `Zone` → `Warehouse`** | Tách bạch tuyệt đối giữa *Kho (`warehouseId`)* và *Đa giác vùng trên bản đồ (`zoneId`)*. Đồng bộ với WMS theo `(siteId, warehouseId)`. |
| **2** | **Tách vật thể vật lý (`locations[]`) khỏi Layer hãng** | Ô kệ, trạm làm việc, cổng giao nhận nằm ở **Tầng 2** với 1 mã `locationId` bất biến; **Tầng 3** chỉ lưu đồ thị chạy (nếu `DIRECT`) và `bindings[]` ánh xạ `locationId` sang `nodeId` / mã trạm hãng / địa chỉ PLC. |
| **3** | **Hệ tọa độ Kho (`Warehouse Frame`) + ghép lên Nhà máy ở Tầng 1** | Bên trong `warehouse_map` đo theo gốc `(0,0)` của kho; `floors[]` có `zMm` + `widthMm`/`heightMm` + `originOffset`/`rotDeg` tùy chọn; Tầng 1 (`site_maps`) ghép kho lên nhà máy qua `warehouses[].originWorld + rotDeg`. |
| **4** | **`Frame` lưu trực tiếp ma trận Affine 6 tham số + tối thiểu 4 điểm mốc** | Ma trận Affine tổng quát có 6 bậc tự do `(a, b, tx, c, d, ty)` nên phải lưu nguyên ma trận (không ép về `rotDeg/scale` làm mất thành phần cắt/méo `shear`). Hiệu chuẩn bắt buộc **$\ge 4$ điểm mốc không thẳng hàng** để hệ dư phương trình đo được sai số thực (`rmsErrorMm`, `maxErrorMm`); ngưỡng chặn Publish mặc định **`maxErrorMm <= 50 mm`**. |
| **5** | **Thang nâng dùng thực thể `elevators[]` + `doors[]`** | Bỏ `pairCode`; hỗ trợ N tầng và 2 cửa (`FRONT`/`BACK`); cửa thang chỉ giữ `zOffsetMm` tùy chọn (mặc định `0`), không lặp `zMm` của tầng. |
| **6** | **`estopGroupId = warehouseId` ở giai đoạn hiện tại** | Khớp thẳng kênh `factory/v1/{site}/{warehouse}/safety/*` và bỏ trường `safetyZone` mơ hồ trên `warehouses[]`. |
| **7** | **Kiểm tra `enforcement` cho CẢ `zones[]` kho VÀ `siteZones[]` theo cả 2 chiều Publish** | `MUTEX_ZONE + VISUAL_ONLY` là **`ERROR`** (chặn Publish). Sửa `warehouse_map` làm suy giảm `capabilities` khiến `siteZones[]` không còn cưỡng chế được cũng bị **`ERROR` chặn Publish**. |
| **8** | **Fail-safe khóa vùng khi lỗi hoặc mất kết nối (mọi chế độ)** | Bất kỳ thiết bị nào lỗi (`ERROR`/`ABORTED`/`TIMEOUT`) hoặc mất kết nối (`OFFLINE`) khi đang giữ/đi qua vùng khóa đều **giữ nguyên khóa ở trạng thái `LOCKED_PENDING_INSPECTION`**, chỉ nhả khi có xác nhận xe đã ra khỏi vùng (`MANUAL_CLEAR` hoặc xác nhận telemetry mới sạch lỗi với tầng có vị trí). |
| **9** | **Versioning độc lập Tầng 1 (`site_maps`) & Tầng 2+3 (`warehouse_maps`) + `Drain Barrier`** | Bản `PUBLISHED` tuyệt đối bất biến. Trước khi Publish/Rollback (cả `warehouse_map` và `site_map`), bật cờ/khóa **`draining`** mà **mọi bên phát lệnh** (`Traffic`, `Workflow`, `Core API`) bắt buộc tôn trọng (ngừng cấp lệnh mới) rồi chờ lệnh dở xả về `0`. |
| **10** | **`Validate + Drain + Publish/Rollback` chạy `ATOMIC` trong 1 transaction** | Giữ `pg_advisory_xact_lock(hashtext('site:' || siteId))` suốt giao dịch để triệt tiêu hoàn toàn race condition giữa Publish Site và Publish Kho. |

---

## 2. Định Danh Thống Nhất (Platform ↔ MQTT ↔ WMS)

| Khái niệm | Schema & REST API | Topic MQTT (`factory/v1/...`) | Ví dụ | Quy tắc bắt buộc |
| :--- | :--- | :--- | :--- | :--- |
| **Nhà máy** | `siteId` | Đoạn 1: `{site}` | `CHU_LAI_01` | Tối đa 1 `site_map` `PUBLISHED` / `siteId`. |
| **Kho độc lập** | `warehouseId` | Đoạn 2: `{warehouse}` *(thay `{zone}`)* | `WH_ASRS_01`, `WH_SHUTTLE_A` | Tối đa 1 `warehouse_map` `PUBLISHED` / `(siteId, warehouseId)`. Đơn vị đồng bộ WMS. |
| **Tầng vật lý** | `floorId` | *(trong map / payload)* | `F1`, `F2` | Duy nhất trong `warehouseId`. |
| **Vị trí vật lý** | `locationId` | *(trong payload lệnh / nhiệm vụ)* | `R02-K1-L03`, `PORT-OUT-01` | **Bất biến qua các version**, duy nhất trong `(siteId, warehouseId)`, **không tái sử dụng mã cũ** cho vị trí vật lý khác. |
| **Đa giác vùng** | `zoneId` | *(trong `zones[]` / `siteZones[]`)* | `MUTEX_CORR_01`, `SITE_SAFE_AB` | Chỉ dùng cho vùng hình học (`SAFE_AREA`, `MUTEX_ZONE`, `NO_GO`, `SPEED_LIMIT`). |
| **Nhóm E-Stop** | `estopGroupId = warehouseId` | `factory/v1/{site}/{warehouse}/safety/{trigger\|estop\|result}` | `WH_ASRS_01` | Giai đoạn này cố định bằng `warehouseId`. |
| **Thiết bị** | `deviceId` + `class` | Đoạn 3–4: `{class}/{id}` | `asrs/GANTRY_001` | `deviceId` duy nhất toàn nền tảng. |

### Quy tắc tách Dữ liệu Tĩnh vs. Dữ liệu Vận hành

- **Dữ liệu Tĩnh (`map_db.warehouse_maps` — chỉ đổi qua version map):** `locations[]` (`id`, `floorId`, `kind`, `xMm`, `yMm`, `zMm`, `approachDegs[]`, `sizeMm`, `maxPayloadKg`, `enabled`).
- **Dữ liệu Vận hành Động (bảng riêng `traffic_ops_db.location_states` + Redis — KHÔNG nằm trong map JSONB):** `occupied`, `handlingUnitId`, `reservedByJobId`, `operationalLock`.

---

## 3. Kiến Trúc Bản Đồ 3 Tầng & Chuỗi Biến Đổi Tọa Độ

```mermaid
flowchart TB
    subgraph T1["TANG 1: Site Master Map - map_db.site_maps (Version rieng theo siteId)"]
        WHList["warehouses[] (warehouseId, originWorld x/y/z, rotDeg)"]
        TLinks["transferLinks[] (WH_A:LOC_OUT -> WH_B:LOC_IN)"]
        SZones["siteZones[] (SafeArea / MutexZone xuyen kho + affectedScopes + enforcement)"]
    end

    subgraph T2["TANG 2: Warehouse Physical Map - map_db.warehouse_maps (Version doc lap theo warehouseId)"]
        Floors["floors[] (id, floor, zMm, widthMm, heightMm, originOffset?, rotDeg?)"]
        Locs["locations[] (locationId bat bien, floorId, x/y/z, approachDegs, sizeMm, maxPayloadKg, enabled)"]
        Elev["elevators[] (elevatorId, deviceId, doors[floorId, locationId, side, zOffsetMm?])"]
        WZones["zones[] (SAFE_AREA, MUTEX_ZONE, NO_GO, SPEED_LIMIT + affectedLayerIds + enforcement)"]
    end

    subgraph T3["TANG 3: Device Layers - Ben trong warehouse_maps (Bat/tat doc lap nhu Layer AutoCAD)"]
        LDir["Layer DIRECT (Shuttle / AGV tu dieu phoi) - capabilities + frames(matrix 6 tham so, >=4 moc) + bindings(loc->node) + graph"]
        LVend["Layer VENDOR_MANAGED (AS/RS S7 / AMR hang ngoai) - capabilities + frames(matrix 6 tham so, >=4 moc) + bindings(loc->PLC/StationID)"]
    end

    WMS["WMS (dong bo theo warehouseId - xem docs/12)"]
    WF["Workflow Engine (Buoc 5 - doc TLinks + pin siteMapVersion)"]
    TR["Traffic Engine (Buoc 4 - doc graph + bindings + zones + pin warehouseMapVersion)"]
    AD["Adapters (Tang 3 - AS/RS S7, Shuttle, AMR)"]

    WMS -. "GET /warehouses/{wh}/map/active?view=wms" .-> Locs
    WF -. "Doc TLinks & ton trong Drain" .-> TLinks
    TLinks --> Locs
    SZones -. "Kiem tra enforcement 2 chieu" .-> LDir
    SZones -. "Kiem tra enforcement 2 chieu" .-> LVend
    TR --> LDir
    TR --> LVend
    TR --> WZones
    LDir --> Locs
    LVend --> Locs
    Elev --> Locs
    TR --> AD
```

### 3.1. Chuỗi quy đổi tọa độ (không mất mát & không nhân lặp)

1. **Ma trận Affine 2D tổng quát (6 tham số) lưu trực tiếp trên `Frame`:**
   $$\begin{bmatrix} x_{\text{floor}} \\ y_{\text{floor}} \\ 1 \end{bmatrix} = \begin{bmatrix} a & b & t_x \\ c & d & t_y \\ 0 & 0 & 1 \end{bmatrix} \begin{bmatrix} x_{\text{local}} \\ y_{\text{local}} \\ 1 \end{bmatrix}, \quad z_{\text{floor}} = z_{\text{local}} + t_z$$
   - Runtime **luôn tính trực tiếp từ `matrix {a, b, tx, c, d, ty}` + `tzMm`** (không tái dựng từ `rotDeg`/`scaleX`/`scaleY` nên bảo toàn 100% thành phần cắt/méo `shear` từ kết quả bình phương tối thiểu `FitAffineLS`!).
   - Nếu người dùng nhập tay chế độ cứng (`calibrationMode = "MANUAL_RIGID"` cho simulator/CAD chuẩn), UI/API sinh ra đúng `matrix {a, b, tx, c, d, ty}` ngay lúc lưu.
2. **Hiệu chuẩn hiện trường (`calibrationMode = "CALIBRATED"`):**
   - **Bắt buộc tối thiểu 4 điểm mốc (`len(controlPoints) >= 4`)** và ít nhất 3 điểm không thẳng hàng.
   - Giải hệ phương trình dư bằng **Least Squares** ra đúng `matrix {a, b, tx, c, d, ty}`, tính sai số thực trên toàn bộ $N \ge 4$ điểm mốc (`rmsErrorMm`, `maxErrorMm`).
   - Ngưỡng mặc định: **`maxAllowedErrorMm = 50`** (`maxErrorMm > maxAllowedErrorMm` → **`ERROR` chặn Publish**).
   - Bắt buộc dùng `CALIBRATED` ($\ge 4$ điểm mốc) cho mọi Layer `VENDOR_MANAGED` chạy SLAM / hệ tọa độ hãng ngoài tham gia `SAFE_AREA` hoặc `MUTEX_ZONE`.
3. **Từ `Floor Frame` → `Warehouse Frame` → `Site World Frame`:**
   - `Floor` → `Warehouse`: áp `floor.originOffset {xMm, yMm}` + `floor.rotDeg` (mặc định `(0,0)` và `0°` tức trùng khít `Warehouse Frame`) và cộng `floor.zMm`.
   - `Warehouse` → `Site World`: áp `warehouse.originWorld {xMm, yMm, zMm}` + `warehouse.rotDeg` khai báo ở Tầng 1 (`site_map`).
4. **Thứ tự tra cứu `Frame`:** `(deviceId, floorId)` → `(layerId, floorId)` → `(deviceClass, floorId)`. Nếu không tìm thấy → trả lỗi `FRAME_NOT_FOUND` (không dùng offset cứng ngầm).

---

## 4. Đặc Tả PostgreSQL DDL (`map_db`) & JSON Schema

### 4.1. PostgreSQL DDL (`deploy/postgres/init/002-map-db.sql`)

```sql
CREATE SCHEMA IF NOT EXISTS map_db;

-- Tầng 1: Bản đồ tổng nhà máy (Version theo site_id)
CREATE TABLE IF NOT EXISTS map_db.site_maps (
    id           TEXT        PRIMARY KEY,
    site_id      TEXT        NOT NULL,
    name         TEXT        NOT NULL,
    version      INTEGER     NOT NULL,
    status       TEXT        NOT NULL CHECK (status IN ('DRAFT', 'PUBLISHED', 'ARCHIVED')),
    document     JSONB       NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    published_at TIMESTAMPTZ,
    UNIQUE (site_id, version)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_site_maps_one_published
    ON map_db.site_maps (site_id)
    WHERE status = 'PUBLISHED';

-- Tầng 2 + 3: Bản đồ từng kho độc lập (Version theo site_id + warehouse_id)
CREATE TABLE IF NOT EXISTS map_db.warehouse_maps (
    id              TEXT        PRIMARY KEY,
    site_id         TEXT        NOT NULL,
    warehouse_id    TEXT        NOT NULL,
    name            TEXT        NOT NULL,
    version         INTEGER     NOT NULL,
    status          TEXT        NOT NULL CHECK (status IN ('DRAFT', 'PUBLISHED', 'ARCHIVED')),
    location_count  INTEGER     NOT NULL DEFAULT 0,
    layer_count     INTEGER     NOT NULL DEFAULT 0,
    zone_count      INTEGER     NOT NULL DEFAULT 0,
    document        JSONB       NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    published_at    TIMESTAMPTZ,
    UNIQUE (site_id, warehouse_id, version)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_warehouse_maps_one_published
    ON map_db.warehouse_maps (site_id, warehouse_id)
    WHERE status = 'PUBLISHED';

-- Trạng thái Drain Barrier (mọi bên phát lệnh bắt buộc kiểm tra trước khi phát job/workflow mới)
CREATE TABLE IF NOT EXISTS map_db.publish_drains (
    scope_key    TEXT        PRIMARY KEY, -- "site:{siteId}" hoặc "wh:{siteId}:{warehouseId}"
    site_id      TEXT        NOT NULL,
    warehouse_id TEXT        NOT NULL DEFAULT '',
    draining     BOOLEAN     NOT NULL DEFAULT FALSE,
    drain_epoch  BIGINT      NOT NULL DEFAULT 0,
    reason       TEXT        NOT NULL DEFAULT '',
    requested_by TEXT        NOT NULL DEFAULT '',
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
```

### 4.2. JSON mẫu — Tầng 1 (`SiteMap`)

```json
{
  "id": "smap_9f2a1b3c4d5e6f70",
  "siteId": "CHU_LAI_01",
  "name": "Nha May Thong Minh Chu Lai",
  "version": 1,
  "status": "PUBLISHED",
  "warehouses": [
    {
      "warehouseId": "WH_ASRS_01",
      "name": "Kho AS/RS Gantry 1",
      "originWorld": { "xMm": 0, "yMm": 0, "zMm": 0 },
      "rotDeg": 0
    },
    {
      "warehouseId": "WH_SHUTTLE_A",
      "name": "Kho 4-Way Shuttle A",
      "originWorld": { "xMm": 5000, "yMm": 0, "zMm": 0 },
      "rotDeg": 0
    }
  ],
  "transferLinks": [
    {
      "id": "TL_ASRS_TO_SHUTTLE",
      "fromWarehouseId": "WH_ASRS_01",
      "fromLocationId": "PORT-OUT-01",
      "toWarehouseId": "WH_SHUTTLE_A",
      "toLocationId": "PORT-IN-01",
      "bidirectional": true,
      "equipmentDeviceId": "CONV_LINK_01"
    }
  ],
  "siteZones": [
    {
      "id": "SITE_MUTEX_CORRIDOR_AB",
      "name": "Hanh lang giao cat giua WH_ASRS_01 va WH_SHUTTLE_A",
      "kind": "MUTEX_ZONE",
      "enforcement": "DISPATCH_GATE",
      "affectedScopes": [
        { "warehouseId": "WH_ASRS_01", "floorId": "F1", "layerIds": ["layer-asrs-s7"] },
        { "warehouseId": "WH_SHUTTLE_A", "floorId": "F1", "layerIds": ["layer-shuttle-4w"] }
      ],
      "polygon": [
        { "x": 2200, "y": -800 },
        { "x": 5800, "y": -800 },
        { "x": 5800, "y": 800 },
        { "x": 2200, "y": 800 }
      ]
    }
  ]
}
```

### 4.3. JSON mẫu — Tầng 2 + 3 (`WarehouseMap`)

```json
{
  "id": "wmap_1a2b3c4d5e6f7081",
  "siteId": "CHU_LAI_01",
  "warehouseId": "WH_MIXED_01",
  "name": "Kho Phoi Hop AS/RS & Shuttle",
  "version": 1,
  "status": "DRAFT",
  "floors": [
    {
      "id": "F1", "name": "Tang 1", "floor": 1,
      "zMm": 0, "widthMm": 16000, "heightMm": 12000,
      "originOffset": { "xMm": 0, "yMm": 0 }, "rotDeg": 0
    },
    {
      "id": "F2", "name": "Tang 2", "floor": 2,
      "zMm": 2000, "widthMm": 16000, "heightMm": 12000,
      "originOffset": { "xMm": 0, "yMm": 0 }, "rotDeg": 0
    }
  ],
  "locations": [
    {
      "id": "PORT-OUT-01",
      "floorId": "F1",
      "kind": "HANDOVER",
      "xMm": 1500, "yMm": 0, "zMm": 0,
      "approachDegs": [0, 180],
      "sizeMm": { "lengthMm": 1200, "widthMm": 1000, "heightMm": 1500 },
      "maxPayloadKg": 1500,
      "enabled": true
    },
    {
      "id": "R02-K1-L03",
      "floorId": "F1",
      "kind": "RACK_SLOT",
      "xMm": -900, "yMm": 3000, "zMm": 3400,
      "approachDegs": [0],
      "sizeMm": { "lengthMm": 1200, "widthMm": 1000, "heightMm": 1400 },
      "maxPayloadKg": 1500,
      "enabled": true
    },
    {
      "id": "LOC-ELEV01-F1",
      "floorId": "F1",
      "kind": "ELEVATOR_DOOR",
      "xMm": 9000, "yMm": 6000, "zMm": 0,
      "approachDegs": [180],
      "sizeMm": { "lengthMm": 1400, "widthMm": 1200, "heightMm": 1800 },
      "maxPayloadKg": 1500,
      "enabled": true
    },
    {
      "id": "LOC-ELEV01-F2",
      "floorId": "F2",
      "kind": "ELEVATOR_DOOR",
      "xMm": 9000, "yMm": 6000, "zMm": 2000,
      "approachDegs": [180],
      "sizeMm": { "lengthMm": 1400, "widthMm": 1200, "heightMm": 1800 },
      "maxPayloadKg": 1500,
      "enabled": true
    }
  ],
  "elevators": [
    {
      "id": "ELEV_01",
      "deviceId": "PLC_ELEV_01",
      "doors": [
        { "floorId": "F1", "locationId": "LOC-ELEV01-F1", "side": "FRONT", "zOffsetMm": 0 },
        { "floorId": "F2", "locationId": "LOC-ELEV01-F2", "side": "FRONT", "zOffsetMm": 0 }
      ]
    }
  ],
  "zones": [
    {
      "id": "MUTEX_HANDOVER_01",
      "floorId": "F1",
      "name": "Vung giao cat cong trung chuyen",
      "kind": "MUTEX_ZONE",
      "enforcement": "DISPATCH_GATE",
      "affectedLayerIds": ["layer-asrs-s7", "layer-shuttle-4w"],
      "polygon": [
        { "x": 400, "y": -800 }, { "x": 2600, "y": -800 },
        { "x": 2600, "y": 800 }, { "x": 400, "y": 800 }
      ]
    }
  ],
  "layers": [
    {
      "id": "layer-asrs-s7",
      "deviceClass": "asrs",
      "controlMode": "VENDOR_MANAGED",
      "capabilities": {
        "reportsPosition": true,
        "supportsPause": false,
        "supportsSegmentBase": false
      },
      "frames": [
        {
          "deviceId": "GANTRY_001",
          "floorId": "F1",
          "calibrationMode": "CALIBRATED",
          "matrix": { "a": 1.0, "b": 0.0, "tx": 0.0, "c": 0.0, "d": 1.0, "ty": 0.0 },
          "tzMm": 0,
          "controlPoints": [
            { "local": { "x": 0, "y": 0 }, "world": { "x": 0, "y": 0 } },
            { "local": { "x": 0, "y": 3000 }, "world": { "x": 0, "y": 3000 } },
            { "local": { "x": 1000, "y": 0 }, "world": { "x": 1000, "y": 0 } },
            { "local": { "x": 1000, "y": 3000 }, "world": { "x": 1000, "y": 3000 } }
          ],
          "rmsErrorMm": 0.0,
          "maxErrorMm": 0.0,
          "maxAllowedErrorMm": 50.0,
          "calibratedAt": "2026-12-15T01:00:00Z"
        }
      ],
      "bindings": [
        { "locationId": "R02-K1-L03", "plcAddr": { "row": 2, "rack": 1, "level": 3 } },
        { "locationId": "PORT-OUT-01", "plcAddr": { "area": 0 } }
      ]
    },
    {
      "id": "layer-shuttle-4w",
      "deviceClass": "shuttle",
      "controlMode": "DIRECT",
      "capabilities": {
        "reportsPosition": true,
        "supportsPause": true,
        "supportsSegmentBase": true
      },
      "frames": [
        {
          "floorId": "F1",
          "calibrationMode": "MANUAL_RIGID",
          "matrix": { "a": 1.0, "b": 0.0, "tx": 1500.0, "c": 0.0, "d": 1.0, "ty": 0.0 },
          "tzMm": 0,
          "rmsErrorMm": 0.0,
          "maxErrorMm": 0.0,
          "maxAllowedErrorMm": 50.0
        },
        {
          "floorId": "F2",
          "calibrationMode": "MANUAL_RIGID",
          "matrix": { "a": 1.0, "b": 0.0, "tx": 1500.0, "c": 0.0, "d": 1.0, "ty": 0.0 },
          "tzMm": 0,
          "rmsErrorMm": 0.0,
          "maxErrorMm": 0.0,
          "maxAllowedErrorMm": 50.0
        }
      ],
      "bindings": [
        { "locationId": "PORT-OUT-01", "nodeId": "F1_N_0_0" },
        { "locationId": "LOC-ELEV01-F1", "nodeId": "F1_N_5_4" },
        { "locationId": "LOC-ELEV01-F2", "nodeId": "F2_N_5_4" }
      ],
      "graph": {
        "nodes": [
          { "id": "F1_N_0_0", "floorId": "F1", "xMm": 1500, "yMm": 0 },
          { "id": "F1_N_5_4", "floorId": "F1", "xMm": 9000, "yMm": 6000 },
          { "id": "F2_N_5_4", "floorId": "F2", "xMm": 9000, "yMm": 6000 }
        ],
        "edges": [
          { "id": "E1", "floorId": "F1", "from": "F1_N_0_0", "to": "F1_N_5_4", "shape": "LINE", "bidirectional": true, "maxSpeedMmps": 1500, "maxWeightKg": 1500, "minWidthMm": 1200 }
        ]
      }
    }
  ]
}
```

---

## 5. Ma Trận Kiểm Tra An Toàn Vùng & Quy Tắc Fail-Safe Giữ Khóa

### 5.1. Ma trận kiểm tra cho CẢ `warehouse_map.zones[]` VÀ `site_map.siteZones[]`

Áp dụng **đối xứng ở cả 2 chiều Publish** (Publish `warehouse_map` kiểm tra cả `zones[]` nội kho lẫn `siteZones[]` của `site_map` đang `PUBLISHED`; Publish `site_map` kiểm tra `siteZones[]` đối chiếu với `layers[]` của tất cả `warehouse_map` đang `PUBLISHED`):

| `zone.kind` | `enforcement` | Điều kiện trên mọi Layer thuộc vùng (`affectedLayerIds` / `affectedScopes`) | Kết quả |
| :--- | :--- | :--- | :--- |
| **`MUTEX_ZONE`** | `VISUAL_ONLY` | *(bất kỳ)* | **`ERROR` — CHẶN PUBLISH** |
| **`MUTEX_ZONE`** | `BASE_HORIZON` | Tất cả layer có `supportsSegmentBase == true` | `OK` *(thiếu 1 layer → **`ERROR`**)* |
| **`MUTEX_ZONE`** / **`SAFE_AREA`** | `PAUSE_AT_GATE` | Tất cả layer có `reportsPosition == true` AND `supportsPause == true` | `OK` *(thiếu 1 layer → **`ERROR`**)* |
| **`MUTEX_ZONE`** | `DISPATCH_GATE` | Tất cả layer có `reportsPosition == true` | `OK` *(khóa ở lúc cấp lệnh; khi lỗi/mất kết nối vẫn giữ khóa theo Mục 5.2)* |
| **`MUTEX_ZONE`** | `DISPATCH_GATE` | Có ít nhất 1 layer có `reportsPosition == false` | **`WARNING` + bắt buộc `requireManualClearOnFault = true`** |
| **`SAFE_AREA`** | `VISUAL_ONLY` | Nếu vùng gắn liên động an toàn / cửa an toàn | **`ERROR` — CHẶN PUBLISH** |
| **`NO_GO`** / **`SPEED_LIMIT`** | `BASE_HORIZON` / `PAUSE_AT_GATE` / `VISUAL_ONLY` | Nếu `VENDOR_MANAGED` không hỗ trợ cưỡng chế tự động | **`WARNING`** *(ghi rõ phải cấu hình đồng bộ trên bản đồ gốc của hãng)* |

### 5.2. Máy trạng thái Fail-Safe giữ khóa vùng khi lỗi hoặc mất kết nối (áp dụng chung mọi chế độ)

```mermaid
stateDiagram-v2
    [*] --> FREE
    FREE --> LOCKED_ACTIVE : Cap quyen vao vung (holder = deviceId, jobId)
    LOCKED_ACTIVE --> FREE : Hoan thanh sach & xac nhan xe da ra ngoai vung
    LOCKED_ACTIVE --> LOCKED_PENDING_INSPECTION : Thiet bi ERROR / ABORTED / TIMEOUT / OFFLINE
    LOCKED_PENDING_INSPECTION --> FREE : Xac nhan xe da ra khoi vung (MANUAL_CLEAR hoac telemetry moi sach loi + ngoai vung)
```

- **Quy tắc cứng (áp dụng chung cho `BASE_HORIZON`, `PAUSE_AT_GATE`, và `DISPATCH_GATE`):**
  1. Bất kỳ khi nào thiết bị đang giữ khóa vùng gặp **`ERROR`**, **`ABORTED`**, **`TIMEOUT`**, hoặc **`OFFLINE` (mất kết nối)** → **KHÔNG BAO GIỜ tự động nhả khóa** (dù job đã bị hủy hoặc báo fail!).
  2. Khóa chuyển sang **`LOCKED_PENDING_INSPECTION`**, phát cảnh báo đỏ lên `ops-console` và chặn mọi thiết bị khác đi vào vùng.
  3. Khóa chỉ được nhả về `FREE` khi **chắc chắn xe đã ra khỏi vùng**:
     - Nếu `reportsPosition == false` (hãng đóng): **BẮT BUỘC `MANUAL_CLEAR`** do kỹ sư xác nhận hiện trường (ghi Audit Log: `operator`, `reason`, `timestamp`).
     - Nếu `reportsPosition == true`: chỉ nhả sau khi thiết bị trở lại `ONLINE`, hết trạng thái lỗi, gửi telemetry **mới** (sau thời điểm phục hồi) xác nhận hình bao xe đã nằm hoàn toàn ngoài vùng + khoảng đệm an toàn — **HOẶC** kỹ sư bấm `MANUAL_CLEAR` sau khi kéo xe ra ngoài.

---

## 6. Giao Thức `Drain Barrier` & `Validate + Publish/Rollback` Nguyên Tử

### 6.1. Giao thức `Drain Barrier` (chống đua lệnh giữa Bên Phát Lệnh và Publish)

Để tránh lỗi TOCTOU (*vừa đếm thấy `activeJobs == 0` thì 2 ms sau `Traffic Engine` lại phát lệnh mới trên bản đồ cũ*), bắt buộc chạy quy trình **2 pha khóa Drain**:

1. **Pha 1 — Bật cờ `DRAINING` (`POST /api/v1/warehouses/{wh}/drain` hoặc `/sites/{site}/drain`):**
   - `spatial-engine` ghi `draining = true`, tăng `drain_epoch = drain_epoch + 1` vào `map_db.publish_drains` (và phát sự kiện `MapDrainChanged` lên Event Bus / Redis).
   - **Nghĩa vụ bắt buộc của mọi bên phát lệnh (`traffic-engine`, `workflow-worker`, `core-api`):**
     - Trước khi khởi tạo bất kỳ nhiệm vụ mới nào cho kho `wh` (hoặc workflow liên kho cho `site`), **phải kiểm tra cờ/khóa `draining`** của cả `wh` lẫn `site` (và đọc từ Redis/DB có lease hoặc fenced theo `drain_epoch`).
     - Nếu `draining == true` → **từ chối phát lệnh mới (`409 MAP_DRAINING`)** hoặc giữ ở hàng đợi chờ `QUEUED_DRAINING`, tuyệt đối không gửi lệnh xuống thiết bị!
2. **Pha 2 — Chờ xả hết lệnh dở (`activeJobs == 0` / `activeSiteWorkflows == 0`) → `Atomic Publish` → Tắt `DRAINING`:**
   - Khi đã xả hết, `spatial-engine` chạy `Validate + Publish` (hoặc `Rollback`) trong **1 transaction duy nhất**, rồi sau khi `COMMIT` thành công mới tắt `draining = false` và phát sự kiện `MapPublished(version)` để các bên phát lệnh tải bản đồ mới trước khi cấp tiếp nhiệm vụ.

### 6.2. Luồng giao dịch `Atomic Validate + Drain + Publish/Rollback`

```mermaid
sequenceDiagram
    participant Op as Operator / Map Studio
    participant SE as spatial-engine
    participant PG as PostgreSQL (map_db)
    participant DP as Dispatchers (Traffic / Workflow)

    Op->>SE: 1. POST /warehouses/{wh}/drain (bat co draining=true)
    SE->>PG: UPDATE map_db.publish_drains SET draining=true, drain_epoch=drain_epoch+1
    SE-->>DP: Event MapDrainChanged (draining=true) -> Ngung phat lenh moi!
    Note over DP: Cac lenh dang chay do chay not toi khi activeJobs == 0

    Op->>SE: 2. POST /warehouses/{wh}/maps/{id}/publish (hoac rollback)
    SE->>PG: BEGIN TX
    SE->>PG: SELECT pg_advisory_xact_lock(hashtext('site:' || siteId))
    SE->>PG: SELECT target map FOR UPDATE + SELECT published site_map + SELECT publish_drains FOR UPDATE
    SE->>SE: Validate noi bo (floors, locations, elevators, bindings, graph, Affine >=4 moc & <=50mm, zones)
    SE->>SE: Validate cheo 2 chieu voi site_map (transferLinks[] VA siteZones[] enforcement!)
    SE->>DP: Kiem tra draining==true VA ActiveWarehouseJobs(site, wh) == 0 [timeout <= 500ms]
    alt Co ERROR hoac chua Drain sach
        SE->>PG: ROLLBACK
        SE-->>Op: 400 / 409 { valid: false, errors[], warnings[] }
    else Hop le 100% & da Drain
        SE->>PG: ARCHIVE ban PUBLISHED cu + SET target = PUBLISHED
        SE->>PG: UPDATE map_db.publish_drains SET draining=false
        SE->>PG: COMMIT
        SE-->>DP: Event MapPublished(wh, newVersion) -> Tai map moi & mo lai phat lenh
        SE-->>Op: 200 { map, warnings[] }
    end
```

### 6.3. Checklist 11 điều kiện Validate bắt buộc (áp dụng cho cả `Publish` VÀ `Rollback`)

1. **Bất biến:** `PUBLISHED` và `ARCHIVED` tuyệt đối không cho `PUT` sửa (`409`).
2. **Định danh duy nhất:** Không trùng `floorId`, `locationId`, `elevatorId`, `zoneId`, `layerId`, `nodeId`, `edgeId`.
3. **Vật lý `locations[]`:** Mỗi `location` có `floorId` hợp lệ, `approachDegs` không rỗng, `sizeMm` & `maxPayloadKg` hợp lệ; `locationId` ổn định và không trùng lặp.
4. **Thang nâng `elevators[]`:** $\ge 2$ cửa; mỗi cửa trỏ tới `floorId` và `locationId` (`kind == ELEVATOR_DOOR`) tồn tại và trùng `floorId`; không lặp `zMm` tầng (chỉ dùng `zOffsetMm`).
5. **Layer `DIRECT` vs `VENDOR_MANAGED`:**
   - `DIRECT`: bắt buộc có `graph.nodes[]`, `edges[]` hợp lệ (không dangling/self-loop), `bindings[].nodeId` tồn tại đúng `floorId`.
   - `VENDOR_MANAGED`: không chứa `graph`; mọi `binding` phải có `vendorStationId` hoặc `plcAddr`.
6. **Hiệu chuẩn Affine (`Frame`):**
   - `matrix {a, b, tx, c, d, ty}` khả nghịch (`|a*d - b*c| > 1e-9`), `floorId` tồn tại.
   - Với `calibrationMode == "CALIBRATED"`: bắt buộc **`len(controlPoints) >= 4`** (không đồng tuyến), **`maxErrorMm <= maxAllowedErrorMm`** (mặc định `50 mm`).
7. **An toàn Vùng nội kho (`warehouse_map.zones[]`):** Khớp 100% Ma trận Mục 5.1 (`MUTEX_ZONE + VISUAL_ONLY` → `ERROR`).
8. **Tham chiếu chéo `transferLinks[]` (2 chiều):**
   - Publish/Rollback Kho → mọi `locationId` mà `site_map` (`PUBLISHED`) trỏ vào kho này vẫn tồn tại, `kind == HANDOVER`, `enabled == true`.
   - Publish/Rollback Site → mọi `transferLink` trỏ vào `warehouseId` có bản `PUBLISHED` và `locationId` (`HANDOVER`, `enabled == true`) tồn tại.
9. **Kiểm tra chéo `siteZones[]` enforcement (2 chiều):**
   - Publish/Rollback Site → mọi `siteZone` đối chiếu `enforcement` với `capabilities` của các Layer trong `warehouse_map` đang `PUBLISHED` theo Ma trận Mục 5.1.
   - Publish/Rollback Kho → mọi `siteZone` của `site_map` đang `PUBLISHED` có dính tới kho này vẫn phải thỏa mãn `enforcement` sau khi áp `layers[]` của bản kho mới (nếu hạ `capabilities` hoặc xóa layer gây mất cưỡng chế → **`ERROR` chặn Publish!**).
10. **Drain Barrier (cho cả Kho và Site):** Khi có thay đổi hình học/link/frame/zone, bắt buộc **`draining == true`** VÀ `activeJobs == 0` (hoặc `activeSiteWorkflows == 0`); lỗi timeout `DrainChecker` → **fail-closed (`409`/`503`)**.
11. **Pin `mapVersion`:** Mọi Job kho ghi `{warehouseId, warehouseMapVersion}` và mọi Workflow liên kho ghi `{siteId, siteMapVersion, warehouseMapVersions{}}` tại thời điểm phát lệnh.

---

## 7. Đặc Tả REST API (`spatial-engine :8081` & `core-api :8080`)

| Service | Method & Path | Chức năng | Ghi chú |
| :--- | :--- | :--- | :--- |
| `spatial-engine` | `GET /api/v1/sites/{site}/maps` | Liệt kê version `site_map` | Mới nhất trước |
| `spatial-engine` | `GET /api/v1/sites/{site}/maps/active` | Lấy `site_map` đang `PUBLISHED` | `404` nếu chưa có |
| `spatial-engine` | `POST /api/v1/sites/{site}/maps` | Tạo `DRAFT` `site_map` | Tự tăng `version` |
| `spatial-engine` | `PUT /api/v1/sites/{site}/maps/{id}` | Sửa `DRAFT` `site_map` | `409` nếu không phải `DRAFT` |
| `spatial-engine` | `POST /api/v1/sites/{site}/drain` | Bật/tắt `draining` cấp Site | Mọi workflow liên kho ngừng phát mới |
| `spatial-engine` | `POST /api/v1/sites/{site}/maps/{id}/validate` | Dry-run Validate (gồm `transferLinks` + `siteZones` enforcement) | Trả `{valid, errors[], warnings[]}` |
| `spatial-engine` | `POST /api/v1/sites/{site}/maps/{id}/publish` | **Atomic** Validate + Drain + Publish `site_map` | Advisory lock cấp `site` |
| `spatial-engine` | `POST /api/v1/sites/{site}/maps/{id}/rollback` | **Atomic** Validate + Drain + Rollback `site_map` | Advisory lock cấp `site` |
| `spatial-engine` | `GET /api/v1/warehouses/{wh}/maps` | Liệt kê version `warehouse_map` | Lọc theo `site` |
| `spatial-engine` | `GET /api/v1/warehouses/{wh}/map/active` | Lấy `warehouse_map` đang `PUBLISHED` | `?view=wms` trả phần tĩnh cho WMS (xem `docs/12`) |
| `spatial-engine` | `POST /api/v1/warehouses/{wh}/maps` | Tạo `DRAFT` `warehouse_map` | `locationId` ổn định & duy nhất |
| `spatial-engine` | `PUT /api/v1/warehouses/{wh}/maps/{id}` | Sửa `DRAFT` `warehouse_map` | `409` nếu đã `PUBLISHED` |
| `spatial-engine` | `POST /api/v1/warehouses/{wh}/drain` | Bật/tắt `draining` cấp Kho | Bên phát lệnh kho ngừng phát job mới |
| `spatial-engine` | `POST /api/v1/warehouses/{wh}/maps/{id}/validate` | Dry-run Validate nội kho + chéo `site_map` (`transferLinks` & `siteZones`) | Trả `{valid, errors[], warnings[]}` |
| `spatial-engine` | `POST /api/v1/warehouses/{wh}/maps/{id}/publish` | **Atomic** Validate + Cross-Check + Drain + Publish `warehouse_map` | Advisory lock cấp `site` |
| `spatial-engine` | `POST /api/v1/warehouses/{wh}/maps/{id}/rollback` | **Atomic** Validate + Cross-Check + Drain + Rollback `warehouse_map` | Advisory lock cấp `site` |
| `spatial-engine` | `POST /api/v1/warehouses/{wh}/maps/generate` | Sinh nhanh bản đồ mẫu 3 tầng (AS/RS + Shuttle + Elevator) | Tùy chọn `publish: true` |
| `spatial-engine` | `POST /api/v1/spatial/calibrate` | Hiệu chuẩn Affine Least Squares (**bắt buộc $\ge 4$ điểm mốc**) | Trả `{matrix, rmsErrorMm, maxErrorMm, withinThreshold}` |
| `spatial-engine` | `POST /api/v1/warehouses/{wh}/locate` | Quy đổi `(device/layer, floor, local)` → `Floor` → `Warehouse` → `Site World` + `zones[]` | Dùng cho Traffic, Safety & Digital Twin |
| `core-api` | `POST /api/v1/warehouses/{wh}/estop` | Kích hoạt E-Stop toàn kho (`estopGroupId = warehouseId`) | Thay thế `/zones/{zone}/estop` |

---

## 8. Luồng Tổng Thể Toàn Hệ Thống (Bản Đồ, An Toàn & Điều Phối)

```mermaid
flowchart LR
    WMS["WMS - xem docs/12"]
    UI["Ops Console & Map Studio 2D (PixiJS)"]
    SP["spatial-engine (:8081) - map_db.site_maps, warehouse_maps, publish_drains"]
    WF["Workflow Engine (Buoc 5) - ton trong Drain, pin siteMapVersion"]
    TR["Traffic Engine (Buoc 4) - ton trong Drain, pin warehouseMapVersion, Fail-Safe Zone Lock"]
    SF["safety-supervisor - Fast-Path E-Stop (< 100ms, estopGroupId = warehouseId)"]
    BUS["EMQX MQTT - factory/v1/{site}/{warehouse}/{class}/{id}/*"]
    AD["Adapters - AS/RS S7, Shuttle, AMR"]

    WMS <--> WF
    WMS -. "Sync map (?view=wms)" .-> SP
    UI <--> SP
    UI --> SF
    WF --> TR
    WF -. "Doc TLinks & Drain" .-> SP
    TR -. "Doc Graph/Bindings/Zones & Drain" .-> SP
    TR <--> BUS
    SF <--> BUS
    BUS <--> AD
```

---

## 9. Phạm Vi Refactor Code Sau Khi Duyệt (Chưa Thực Hiện)

1. **`pkg/canonical/`**: Đổi `Zone` → `Warehouse` (`DeviceRef`, `WarehouseTopic`, `EStop`, `SafetyTrigger`, `SafetyResult`).
2. **`internal/platform/config/`**, **`internal/safety/`**, **`internal/api/`**, **`internal/registry/`**, **`cmd/*`**, **`deploy/docker-compose.yml`**: Đồng bộ `WAREHOUSE_ID` và route `/api/v1/warehouses/{warehouse}/estop`.
3. **`internal/spatial/`** & **`deploy/postgres/init/002-map-db.sql`**: Triển khai `site_maps`, `warehouse_maps`, `publish_drains`, `Frame.Matrix` (6 tham số), `FitAffineLS` ($\ge 4$ điểm mốc, `<= 50 mm`), Validate 2 chiều (`transferLinks` + `siteZones` enforcement), `DrainChecker`, và `Atomic Publish/Rollback` bằng `pg_advisory_xact_lock`.
4. **`web/ops-console/`**: Chuyển API sang `/warehouses/{wh}/*`, chọn Kho + bật/tắt Layer (`DIRECT`/`VENDOR_MANAGED`), vẽ `locations[]`/`elevators[]`, nhập $\ge 4$ điểm mốc Affine xem `rmsErrorMm`/`maxErrorMm`, bật Drain trước khi Publish, hiển thị `errors[]`/`warnings[]`.
5. **Kiểm thử:** Unit tests + E2E đa kho + Live PostgreSQL test (bao gồm test chặn 2 chiều `transferLinks` & `siteZones`, test `MUTEX_ZONE + VISUAL_ONLY`, test `< 4` điểm mốc, test chặn Publish khi chưa bật `draining` hoặc còn `activeJobs > 0`).
