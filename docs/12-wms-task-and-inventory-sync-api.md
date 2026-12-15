# 12. Đặc Tả API Nhiệm Vụ & Đồng Bộ Vị Trí Giữa WMS và Smart Factory Platform

> **Trạng thái tài liệu:** `PROPOSED v1.0 — CHỜ DUYỆT & ĐỒNG BỘ VỚI ĐỘI WMS`  
> **Đối tượng đọc:** Nhóm phát triển **WMS** và nhóm phát triển **Smart Factory Platform (WCS/RCS)**.  
> **Tài liệu liên quan:** Cấu trúc bản đồ 3 tầng, hệ tọa độ và quy tắc Publish xem tại [11-three-tier-spatial-map-and-wms-contract.md](./11-three-tier-spatial-map-and-wms-contract.md).

---

## 1. Nguyên Tắc Ranh Giới Giữa WMS và Smart Factory Platform

| Trách nhiệm | WMS giữ | Smart Factory Platform (WCS/RCS) giữ |
| :--- | :---: | :---: |
| Quản lý SKU, Lô (Lot), Hạn sử dụng (FEFO), Phiếu nhập/xuất ERP | **Có** | Không |
| Quản lý tồn kho gắn vào cặp `(warehouseId, locationId)` | **Có** | Chỉ giữ trạng thái vật lý ô (`occupied`, `handlingUnitId`, `reservedByJobId`, `operationalLock`) |
| Định nghĩa bản đồ 3 tầng, hình học `locations[]`, `layers[]`, `Affine`, `zones[]` | Chỉ đọc bản tĩnh (`?view=wms`) | **Có** (`spatial-engine`) |
| Chọn thiết bị (AS/RS, Shuttle, AMR), ghép `Dual-Cycle`, tìm đường `SIPP`, khóa vùng chống va chạm, bắt tay PLC | Không | **Có** (`workflow-worker`, `traffic-engine`, `adapters`) |
| An toàn E-Stop (`< 100 ms`) & khóa vùng khi lỗi (`LOCKED_PENDING_INSPECTION`) | Chỉ nhận sự kiện cảnh báo | **Có** (`safety-supervisor`, `traffic-engine`) |

### Quy ước định danh cốt lõi (thống nhất với đồng nghiệp WMS)
- **`siteId`**: Mã nhà máy / khu phức hợp (VD: `CHU_LAI_01`).
- **`warehouseId`**: Mã 1 kho độc lập (VD: `WH_ASRS_01`, `WH_SHUTTLE_A`). **WMS đồng bộ bản đồ và tồn kho theo `(siteId, warehouseId)`** — không dùng `siteId` làm mã kho.
- **`locationId`**: Mã vị trí vật lý bất biến trong kho (VD: `R02-K1-L03`, `PORT-OUT-01`, `WS-01`). Không tự sinh UUID ngẫu nhiên qua các version map và không tái sử dụng mã cũ cho vị trí khác.

---

## 2. Đồng Bộ Bản Đồ Tĩnh & Trạng Thái Vận Hành Vị Trí

### 2.1. Đồng bộ bản đồ tĩnh (Static Master Data)
- **Endpoint:** `GET /api/v1/warehouses/{warehouseId}/map/active?site={siteId}&view=wms`
- **Khi nào gọi:** Khi WMS khởi động, hoặc ngay sau khi nhận sự kiện `MapPublished` (`{siteId, warehouseId, version, publishedAt}`).
- **Response mẫu:**

```json
{
  "siteId": "CHU_LAI_01",
  "warehouseId": "WH_ASRS_01",
  "version": 3,
  "publishedAt": "2026-12-15T02:00:00Z",
  "floors": [
    { "id": "F1", "name": "Tang 1", "floor": 1, "zMm": 0 }
  ],
  "locations": [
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
      "id": "PORT-OUT-01",
      "floorId": "F1",
      "kind": "HANDOVER",
      "xMm": 1500, "yMm": 0, "zMm": 0,
      "approachDegs": [0, 180],
      "sizeMm": { "lengthMm": 1200, "widthMm": 1000, "heightMm": 1500 },
      "maxPayloadKg": 1500,
      "enabled": true
    }
  ]
}
```

### 2.2. Trạng thái vận hành vị trí (Dynamic Operational State — tách khỏi bảng bản đồ)
- Lưu ở bảng riêng (`traffic_ops_db.location_states` + Redis), cập nhật tức thời theo từng nhiệm vụ mà không bao giờ sửa `map_db.warehouse_maps`:
  - `GET /api/v1/warehouses/{warehouseId}/locations/states`
  - `PATCH /api/v1/warehouses/{warehouseId}/locations/{locationId}/lock` *(khóa/mở khóa bảo trì 1 ô kệ)*

```json
{
  "warehouseId": "WH_ASRS_01",
  "locationId": "R02-K1-L03",
  "occupied": true,
  "handlingUnitId": "PLT-20261215-0042",
  "reservedByTaskId": "",
  "operationalLock": false,
  "updatedAt": "2026-12-15T02:10:05Z"
}
```

---

## 3. API Nhiệm Vụ WMS (Task / Order API)

### 3.1. Danh sách Endpoint

| Method & Path | Mục đích | Ghi chú |
| :--- | :--- | :--- |
| `POST /api/v1/tasks` | Tạo nhiệm vụ Nhập / Xuất / Di chuyển nội kho hoặc liên kho | Bắt buộc có `idempotencyKey` (hoặc `externalTaskId`) chống gửi trùng |
| `GET /api/v1/tasks/{taskId}` | Tra cứu chi tiết nhiệm vụ & các chặng thực thi | Trả kèm `pinnedMapVersions` & mã lỗi chi tiết |
| `GET /api/v1/tasks?warehouseId=...&status=...` | Liệt kê nhiệm vụ đang chạy / lịch sử | Hỗ trợ phân trang |
| `POST /api/v1/tasks/{taskId}/cancel` | Yêu cầu hủy nhiệm vụ đang chạy | Chấp nhận hoặc từ chối tùy pha cơ khí (VD cầu trục đang hạ hàng không hủy ngang) |
| `POST /api/v1/zones/{zoneId}/manual-clear` | Xác nhận hiện trường & nhả khóa vùng `LOCKED_PENDING_INSPECTION` | Chỉ kỹ sư có quyền vận hành/an toàn, bắt buộc ghi `operator` & `reason` |

### 3.2. Request tạo nhiệm vụ (`POST /api/v1/tasks`)

Hỗ trợ thống nhất 3 loại nhiệm vụ qua đúng 1 payload (WMS không phải gọi API khác nhau cho từng hãng thiết bị!):
- `INBOUND`: từ cổng nhập (`fromLocationId`) vào ô lưu trữ (`toLocationId`) trong cùng kho.
- `OUTBOUND`: từ ô lưu trữ (`fromLocationId`) ra cổng xuất (`toLocationId`) trong cùng kho.
- `TRANSFER`: chuyển hàng nội kho hoặc **liên kho** (`fromWarehouseId != toWarehouseId`, Workflow Engine tự tra `transferLinks[]` ở `site_map` để nối chặng!).

```json
{
  "externalTaskId": "WMS-ORD-20261215-0088",
  "type": "TRANSFER",
  "siteId": "CHU_LAI_01",
  "from": {
    "warehouseId": "WH_ASRS_01",
    "locationId": "R02-K1-L03"
  },
  "to": {
    "warehouseId": "WH_SHUTTLE_A",
    "locationId": "WS-01"
  },
  "handlingUnit": {
    "id": "PLT-20261215-0042",
    "weightKg": 950,
    "sizeMm": { "lengthMm": 1200, "widthMm": 1000, "heightMm": 1350 }
  },
  "priority": 5,
  "expectedMapVersions": {
    "WH_ASRS_01": 3
  },
  "traceId": "wms-trace-9a8b7c"
}
```

### 3.3. Quy tắc kiểm tra, Pin `mapVersion` & tôn trọng `Drain Barrier`

Khi nhận `POST /api/v1/tasks`, nền tảng thực hiện theo đúng thứ tự:
1. **Idempotency:** Nếu `externalTaskId` đã tồn tại → trả về chính `taskId` cũ (`200 OK`), tuyệt đối không phát lệnh lần 2 xuống PLC/Robot.
2. **Kiểm tra `Drain Barrier`:**
   - Kiểm tra cờ `draining` của `from.warehouseId`, `to.warehouseId` (và của `siteId` nếu là `TRANSFER` liên kho).
   - Nếu đang `draining == true` → **từ chối phát mới với `409 Conflict` (`code: "MAP_DRAINING"`)** *(hoặc nếu bật chế độ hàng đợi chờ thì ghi trạng thái `QUEUED_DRAINING` và chỉ kích hoạt sau khi bản đồ mới `PUBLISHED` và `draining == false`!)*.
3. **Kiểm tra bản đồ & sức chứa:**
   - Đối chiếu `expectedMapVersions` (nếu WMS gửi kèm) với version đang `PUBLISHED`; nếu lệch → trả `409 MAP_VERSION_MISMATCH` để WMS đồng bộ lại `?view=wms`.
   - Kiểm tra `locationId` tồn tại, `enabled == true`, không bị `operationalLock`, và `handlingUnit.weightKg <= location.maxPayloadKg`.
4. **Pin phiên bản bản đồ:**
   - Ghi cứng `{ siteMapVersion, warehouseMapVersions: { "WH_ASRS_01": 3, "WH_SHUTTLE_A": 2 } }` vào bản ghi nhiệm vụ ngay lúc tạo. Toàn bộ vòng đời nhiệm vụ chạy nhất quán theo đúng snapshot version đã pin đó.

### 3.4. Response mẫu (`202 Accepted`)

```json
{
  "taskId": "tsk_4f8c2a1b9e0d3c7a",
  "externalTaskId": "WMS-ORD-20261215-0088",
  "status": "ACCEPTED",
  "pinnedMapVersions": {
    "siteMapVersion": 1,
    "warehouses": {
      "WH_ASRS_01": 3,
      "WH_SHUTTLE_A": 2
    }
  },
  "createdAt": "2026-12-15T02:15:00Z"
}
```

---

## 4. Vòng Đời Nhiệm Vụ & Sự Kiện Đẩy Về WMS (Callback / Event Bus)

### 4.1. Sơ đồ trạng thái nhiệm vụ

```mermaid
stateDiagram-v2
    [*] --> ACCEPTED : POST /api/v1/tasks hop le
    ACCEPTED --> QUEUED : Cho may ranh / cho cong / cho khoa vung
    QUEUED --> DISPATCHED : Da giao thiet bi (Adapter ACK=true)
    DISPATCHED --> LOADING : Dang lay hang
    LOADING --> IN_TRANSIT : Da nang hang, dang di chuyen
    IN_TRANSIT --> UNLOADING : Dang ha hang tai dich
    UNLOADING --> COMPLETED : Hoan thanh & xac nhan vi tri sach
    ACCEPTED --> CANCELLED : Huy truoc khi giao
    QUEUED --> CANCELLED : Huy trong hang doi
    DISPATCHED --> CANCELLED : Huy thanh cong (hoac tra hang ve vi tri cu)
    DISPATCHED --> FAILED : Loi PLC / Robot / mat ket noi
    LOADING --> FAILED : Loi trong luc lay hang
    IN_TRANSIT --> FAILED : Loi / mat ket noi (giu khoa vung LOCKED_PENDING_INSPECTION)
    UNLOADING --> FAILED : Loi trong luc ha hang
```

### 4.2. Sự kiện đẩy về WMS (Transactional Outbox → Webhook HTTP hoặc MQTT)

Mọi sự kiện đều có `eventId` duy nhất, `seq` tăng dần theo `taskId` (để WMS khử trùng lặp và giữ đúng thứ tự):

```json
{
  "eventId": "evt_0192837465ab",
  "seq": 4,
  "taskId": "tsk_4f8c2a1b9e0d3c7a",
  "externalTaskId": "WMS-ORD-20261215-0088",
  "event": "TASK_COMPLETED",
  "status": "COMPLETED",
  "siteId": "CHU_LAI_01",
  "warehouseId": "WH_SHUTTLE_A",
  "locationId": "WS-01",
  "handlingUnitId": "PLT-20261215-0042",
  "deviceId": "SHUTTLE_001",
  "pinnedMapVersion": 2,
  "errorCode": "",
  "message": "Pallet delivered to WS-01",
  "ts": "2026-12-15T02:17:42Z"
}
```

### 4.3. Sự kiện bất thường & khóa vùng an toàn (`ZONE_LOCKED_PENDING_INSPECTION`)
Khi 1 nhiệm vụ đang đi qua `MUTEX_ZONE` bị lỗi hoặc mất kết nối:
1. Platform đẩy sự kiện `TASK_FAILED` (kèm `errorCode`, VD `Error_02`, `PLC_CLOCK_TIMEOUT`, `DEVICE_OFFLINE`) **VÀ** sự kiện cảnh báo `ZONE_LOCKED_PENDING_INSPECTION` (`{siteId, warehouseId, zoneId, holderDeviceId, taskId}`).
2. Mọi nhiệm vụ mới của WMS có lộ trình đi qua `zoneId` đó sẽ ở trạng thái `QUEUED` (không báo lỗi giả, tự chạy tiếp ngay khi kỹ sư xác nhận xe đã ra khỏi vùng và mở khóa!).

---

## 5. Luồng Tương Tác End-to-End Giữa WMS và Platform

```mermaid
sequenceDiagram
    participant WMS as WMS
    participant SP as spatial-engine (:8081)
    participant OR as Workflow & Traffic (Buoc 4-5)
    participant AD as Device Adapters (AS/RS, Shuttle)

    Note over WMS,SP: 1. Dong bo danh muc vi tri tinh theo warehouseId
    WMS->>SP: GET /api/v1/warehouses/WH_ASRS_01/map/active?view=wms
    SP-->>WMS: version=3, locations[R02-K1-L03, PORT-OUT-01...]

    Note over WMS,AD: 2. Phat nhiem vu & Pin version ban do
    WMS->>OR: POST /api/v1/tasks (WH_ASRS_01:R02-K1-L03 -> WH_SHUTTLE_A:WS-01)
    OR->>SP: Kiem tra Drain Barrier (site & 2 kho) + tra transferLinks & bindings
    alt Dang DRAINING cho Publish ban do
        OR-->>WMS: 409 MAP_DRAINING
    else San sang
        OR-->>WMS: 202 ACCEPTED (taskId, pinnedMapVersions)
        OR->>AD: Chang 1: OUTBOUND row=2, rack=1, level=3 (GANTRY_001)
        AD-->>OR: ACK + Telemetry -> COMPLETED tai PORT-OUT-01
        OR-->>WMS: Event LEG_COMPLETED (PORT-OUT-01)
        OR->>AD: Chang 2: MOVE/LIFT (SHUTTLE_001 -> WS-01)
        AD-->>OR: ACK + Telemetry -> COMPLETED tai WS-01
        OR-->>WMS: Event TASK_COMPLETED (WS-01)
    end
```

---

## 6. Bảng Mã Lỗi Chuẩn Trả Về Cho WMS

| HTTP | `code` | Ý nghĩa | Hành động khuyến nghị cho WMS |
| :-: | :--- | :--- | :--- |
| `400` | `INVALID_PAYLOAD` | Thiếu trường bắt buộc hoặc giá trị âm/sai kiểu | Kiểm tra request |
| `404` | `LOCATION_NOT_FOUND` | `locationId` không tồn tại trên bản đồ `PUBLISHED` của `warehouseId` | Gọi lại `?view=wms` để đồng bộ bản đồ mới |
| `409` | `MAP_DRAINING` | Kho hoặc Site đang ở trạng thái `DRAINING` để Publish bản đồ mới | Retry sau vài giây bằng cùng `externalTaskId` |
| `409` | `MAP_VERSION_MISMATCH` | `expectedMapVersions` cũ hơn bản đang `PUBLISHED` | Đồng bộ lại `?view=wms` rồi gửi lại |
| `409` | `LOCATION_DISABLED` | Ô kệ đang bị tắt (`enabled=false`) hoặc khóa bảo trì (`operationalLock=true`) | Chọn ô kệ khác |
| `422` | `PAYLOAD_EXCEEDS_LIMIT` | `weightKg > location.maxPayloadKg` hoặc vượt kích thước `sizeMm` | Chọn ô kệ chịu tải phù hợp |
| `503` | `ZONE_ESTOP_ACTIVE` | Kho đang bị dừng khẩn cấp (`ESTOP`) | Chờ mở khóa E-Stop (`RESUME`) |
