# 03. Thiết Kế Database Schema Chuẩn Hóa & Redis Keyspace

Tài liệu này thiết kế mô hình dữ liệu chuẩn hóa (3NF, hỗ trợ **PostgreSQL 16** làm chuẩn chính và dễ dàng tương thích **MySQL 8.0**) cho dự án mới, kế thừa toàn bộ độ sâu nghiệp vụ từ **38 bảng `tes-init.sql`** + **3 bảng `hub-connecter-init.sql`** của hệ thống Hà Đồ, đồng thời giải quyết triệt để các hạn chế phi chuẩn hóa của hệ thống cũ.

---

## 1. Chiến Lược Chuẩn Hóa So Với Schema Hà Đồ Cũ

| Vấn Đề Ở Schema Hà Đồ (`tes-init.sql`) | Giải Pháp Thiết Kế Trong Dự Án Mới |
| :--- | :--- |
| Lưu danh sách ID dạng chuỗi CSV (`map_zone.nodes`, `map_station.wait_zone_ids`, `segment.nodes`, `robot.station_codes`, `robot.sub_map_ids`) không thể đánh index hay ràng buộc FK. | Tách sang các **bảng quan hệ liên kết chuẩn hóa** (`map_zone_nodes`, `map_station_nodes`, `map_station_wait_zones`, `traffic_segment_nodes`, `device_sub_maps`) với khóa chính kép và khóa ngoại rõ ràng. |
| Dùng mốc thời gian giả `'1971-01-01'` và `'1970-01-01 10:00:00'` thay cho giá trị rỗng. | Dùng `TIMESTAMPTZ NULL` chuẩn ISO-8601 (UTC) để phản ánh đúng ngữ nghĩa chưa xảy ra sự kiện. |
| Trộn trạng thái nóng thay đổi 5–10 lần/giây (`t_navi.reserve`, `t_navi.plan`, `robot.current_point`) trực tiếp trong MySQL cùng dữ liệu giao dịch. | **Phân tách Hot / Warm / Cold Storage:** Trạng thái tọa độ & khóa giao thông thời gian thực lưu trong **RAM + Redis**; SQL chỉ lưu bản ghi bền vững (`traffic_reservations` dạng audit/checkpoint, `deadlock_loops`, `safe_area_locks`) và cấu hình gốc. |
| Dùng `t_sequence` + stored function `f_incr()` sinh ID gây khóa ghi tập trung trên 1 dòng DB. | Sử dụng **UUIDv7** (hoặc **Snowflake 64-bit BIGINT** có thứ tự theo thời gian) sinh phân tán tại tầng ứng dụng, không khóa DB. |
| Tất cả 38 bảng nằm chung 1 schema `tes` không rõ biên giới sở hữu. | Phân tách rõ theo **4 Schema/Database logic** tương ứng với từng Microservice: `map_db`, `fleet_dal_db`, `orchestrator_db`, `traffic_ops_db` (kèm `iam_db`). |

---

## 2. Sơ Đồ Quan Hệ Thực Thể Tổng Thể (ERD)

```mermaid
erDiagram
    WAREHOUSE ||--o{ REGION : "contains"
    REGION ||--o{ MAP_VERSION : "has versions"
    MAP_VERSION ||--o{ SUB_MAP : "contains"
    SUB_MAP ||--o{ MAP_NODE : "contains"
    SUB_MAP ||--o{ MAP_EDGE : "connects"
    MAP_NODE ||--o{ MAP_EDGE : "from_node / to_node"
    MAP_NODE ||--o{ MAP_LINK : "cross-submap link"
    MAP_VERSION ||--o{ MAP_ZONE : "defines"
    MAP_ZONE ||--o{ MAP_ZONE_NODE : "includes"
    MAP_NODE ||--o{ MAP_ZONE_NODE : "belongs to"
    MAP_VERSION ||--o{ MAP_STATION : "defines"
    MAP_STATION ||--o{ MAP_STATION_NODE : "binds"
    MAP_VERSION ||--o{ TRAFFIC_SEGMENT : "defines"
    TRAFFIC_SEGMENT ||--o{ TRAFFIC_SEGMENT_NODE : "locks"
    MAP_VERSION ||--o{ SAFE_AREA : "protects"

    DEVICE_MODEL ||--o{ DEVICE : "specifies"
    FLEET_GROUP ||--o{ DEVICE : "groups"
    FLEET_GROUP ||--o{ FLEET_GROUP_ZONE : "operates in"
    DEVICE ||--o| DEVICE_ENDPOINT : "connects via DAL"
    PLC_CONTROLLER ||--o{ PLC_REGISTER_MAPPING : "maps signals"
    CONTAINER_LAYOUT ||--o{ CONTAINER : "dimensions"
    DEVICE ||--o{ CONTAINER : "carries"

    TASK ||--o{ TASK_DEPENDENCY : "depends on"
    TASK ||--o{ STEP : "decomposed into"
    STEP ||--o{ STEP_DEPENDENCY : "ordered by"
    STEP ||--o{ DEVICE_COMMAND : "dispatches"
    TASK ||--o{ STATION_HANDOVER : "synchronizes"
    DEVICE ||--o{ STEP : "assigned to"
    DEVICE ||--o{ DEVICE_COMMAND : "executes"
    DEVICE ||--o{ TRAFFIC_RESERVATION : "holds lock"
    TRAFFIC_SEGMENT ||--o{ TRAFFIC_RESERVATION : "reserved by"
    DEADLOCK_LOOP ||--o{ AVOIDANCE_PLAN : "resolved by"
```

---

## 3. Miền 1: Quản Lý Bản Đồ Đa Tầng (Node / Edge / Link / Zone / Station / Segment / Safe Area)

Schema `map_db` (thuộc sở hữu của **`map-topology-service`**):

```sql
-- ============================================================================
-- SCHEMA 1: MAP & TOPOLOGY (map_db)
-- ============================================================================

CREATE TABLE warehouses (
    warehouse_id    VARCHAR(32)  PRIMARY KEY,
    name            VARCHAR(128) NOT NULL,
    timezone        VARCHAR(64)  NOT NULL DEFAULT 'Asia/Ho_Chi_Minh',
    status          VARCHAR(16)  NOT NULL DEFAULT 'ACTIVE', -- ACTIVE, INACTIVE
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE TABLE regions (
    region_id       VARCHAR(32)  PRIMARY KEY,
    warehouse_id    VARCHAR(32)  NOT NULL REFERENCES warehouses(warehouse_id),
    region_code     VARCHAR(64)  NOT NULL,
    region_name     VARCHAR(128) NOT NULL,
    region_type     VARCHAR(32)  NOT NULL, -- AGV_AREA, PALLET_SHUTTLE_AREA, HYBRID_AREA
    active_map_id   BIGINT       NULL,     -- Con trỏ phiên bản bản đồ đang hiệu lực
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    UNIQUE (warehouse_id, region_code)
);

-- Quản lý phiên bản bản đồ (thay thế map_region_info + map_history + map_draft)
CREATE TABLE map_versions (
    map_id          BIGINT       PRIMARY KEY, -- Snowflake / Sequence
    region_id       VARCHAR(32)  NOT NULL REFERENCES regions(region_id),
    map_name        VARCHAR(128) NOT NULL,
    version_no      INT          NOT NULL,
    qr_version      INT          NOT NULL DEFAULT 1,
    lifecycle_state VARCHAR(16)  NOT NULL DEFAULT 'DRAFT', -- DRAFT, PUBLISHED, ARCHIVED
    offset_x_mm     INT          NOT NULL DEFAULT 0,
    offset_y_mm     INT          NOT NULL DEFAULT 0,
    artifact_url    VARCHAR(512) NOT NULL DEFAULT '', -- Link tải file bản đồ tổng (.pb/.json)
    robot_map_url   VARCHAR(512) NOT NULL DEFAULT '', -- Link bản đồ rút gọn cho robot
    commit_message  VARCHAR(255) NOT NULL DEFAULT '',
    created_by      VARCHAR(64)  NOT NULL DEFAULT '',
    published_at    TIMESTAMPTZ  NULL,
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    UNIQUE (region_id, version_no)
);

-- Bản đồ con theo từng tầng hoặc từng loại hệ thiết bị (kế thừa map_sub_map)
CREATE TABLE sub_maps (
    sub_map_id      BIGINT       PRIMARY KEY,
    map_id          BIGINT       NOT NULL REFERENCES map_versions(map_id) ON DELETE CASCADE,
    sub_map_code    VARCHAR(64)  NOT NULL,
    sub_map_type    VARCHAR(32)  NOT NULL, -- AGV, PALLET_SHUTTLE, SPEEDY_SHUTTLE, SLAM, ELEVATOR, PALLET_CONVEYOR, BOX_LINE
    floor_level     INT          NOT NULL DEFAULT 1,
    width_mm        INT          NOT NULL DEFAULT 0,
    height_mm       INT          NOT NULL DEFAULT 0,
    offset_x_mm     INT          NOT NULL DEFAULT 0,
    offset_y_mm     INT          NOT NULL DEFAULT 0,
    slam_grid_url   VARCHAR(512) NOT NULL DEFAULT '',
    bg_image_url    VARCHAR(512) NOT NULL DEFAULT '',
    bg_resolution   INT          NOT NULL DEFAULT 0,
    render_order    INT          NOT NULL DEFAULT 0,
    UNIQUE (map_id, sub_map_code)
);

-- Nút bản đồ (chuẩn hóa từ map_node + map_qr_info + map_node_alias)
CREATE TABLE map_nodes (
    node_id             BIGINT       PRIMARY KEY,
    map_id              BIGINT       NOT NULL REFERENCES map_versions(map_id) ON DELETE CASCADE,
    sub_map_id          BIGINT       NOT NULL REFERENCES sub_maps(sub_map_id) ON DELETE CASCADE,
    node_code           VARCHAR(64)  NOT NULL, -- Mã định danh logic duy nhất trong map (node_id_uni)
    alias_code          VARCHAR(64)  NULL,     -- Bí danh hiển thị / WMS location code
    qr_code             VARCHAR(64)  NULL,     -- Mã QR mặt sàn gắn với node
    x_mm                INT          NOT NULL,
    y_mm                INT          NOT NULL,
    z_mm                INT          NOT NULL DEFAULT 0,
    node_role           VARCHAR(32)  NOT NULL DEFAULT 'WAYPOINT', -- WAYPOINT, STORAGE, CHARGE, STATION, ELEVATOR_CABIN, TRANSFER, REST, AVOID
    rail_type           VARCHAR(16)  NOT NULL DEFAULT 'NONE',     -- NONE, MAIN_RAIL (mẹ), SUB_RAIL (con - kho 4-way shuttle)
    -- Ràng buộc giao thông & động học tại điểm
    allow_robot_rotate  BOOLEAN      NOT NULL DEFAULT TRUE,
    allow_pod_rotate    BOOLEAN      NOT NULL DEFAULT TRUE,
    allow_avoid         BOOLEAN      NOT NULL DEFAULT TRUE,
    allow_stop          BOOLEAN      NOT NULL DEFAULT TRUE,
    high_precision      BOOLEAN      NOT NULL DEFAULT FALSE,
    stay_theta_deg      NUMERIC(6,2) NULL,
    reach_distance_mm   INT          NOT NULL DEFAULT 20,
    reach_theta_deg     NUMERIC(5,2) NOT NULL DEFAULT 2.0,
    -- Thuộc tính sạc (nếu node_role = CHARGE)
    charge_dir_deg      NUMERIC(6,2) NULL,
    charge_back_dist_mm INT          NULL,
    -- Trạng thái khóa hành chính
    traffic_status      VARCHAR(24)  NOT NULL DEFAULT 'OPEN', -- OPEN, NO_LOADED_PASS, BLOCKED
    status_reason       VARCHAR(255) NOT NULL DEFAULT '',
    metadata            JSONB        NOT NULL DEFAULT '{}'::jsonb,
    UNIQUE (map_id, node_code)
);
CREATE INDEX idx_map_nodes_submap ON map_nodes(sub_map_id);
CREATE INDEX idx_map_nodes_qr     ON map_nodes(map_id, qr_code) WHERE qr_code IS NOT NULL;
CREATE INDEX idx_map_nodes_alias  ON map_nodes(map_id, alias_code) WHERE alias_code IS NOT NULL;

-- Cạnh có hướng kết nối 2 nút (chuẩn hóa từ map_edge)
CREATE TABLE map_edges (
    edge_id             BIGINT       PRIMARY KEY,
    map_id              BIGINT       NOT NULL REFERENCES map_versions(map_id) ON DELETE CASCADE,
    sub_map_id          BIGINT       NOT NULL REFERENCES sub_maps(sub_map_id) ON DELETE CASCADE,
    from_node_id        BIGINT       NOT NULL REFERENCES map_nodes(node_id) ON DELETE CASCADE,
    to_node_id          BIGINT       NOT NULL REFERENCES map_nodes(node_id) ON DELETE CASCADE,
    geometry_type       VARCHAR(16)  NOT NULL DEFAULT 'STRAIGHT', -- STRAIGHT, BEZIER, ARC
    control_points      JSONB        NULL,                        -- Danh sách tọa độ điểm điều khiển Bezier [{x,y},...]
    length_mm           INT          NOT NULL,
    base_cost           NUMERIC(10,2) NOT NULL DEFAULT 1.0,       -- Trọng số tìm đường cơ sở
    travel_posture      VARCHAR(16)  NOT NULL DEFAULT 'ANY',      -- ANY, FORWARD_ONLY, REVERSE_ONLY, LATERAL
    max_velocity_mms    INT          NOT NULL DEFAULT 1500,       -- mm/s
    max_accel_mms2      INT          NOT NULL DEFAULT 800,        -- mm/s^2
    limit_dev_width_mm  INT          NULL,
    limit_load_width_mm INT          NULL,
    limit_height_mm     INT          NULL,
    limit_weight_kg     NUMERIC(8,2) NULL,
    relative_nav        BOOLEAN      NOT NULL DEFAULT FALSE,
    obs_bypass_enabled  BOOLEAN      NOT NULL DEFAULT FALSE,
    obs_bypass_dist_mm  INT          NOT NULL DEFAULT 0,
    is_enabled          BOOLEAN      NOT NULL DEFAULT TRUE,
    metadata            JSONB        NOT NULL DEFAULT '{}'::jsonb,
    UNIQUE (sub_map_id, from_node_id, to_node_id)
);
CREATE INDEX idx_map_edges_from ON map_edges(from_node_id);
CREATE INDEX idx_map_edges_to   ON map_edges(to_node_id);

-- Liên kết liên tầng / liên sub-map (chuẩn hóa từ map_link - VD: tầng 1 <-> thang nâng <-> tầng 2)
CREATE TABLE map_links (
    link_id             BIGINT       PRIMARY KEY,
    map_id              BIGINT       NOT NULL REFERENCES map_versions(map_id) ON DELETE CASCADE,
    from_sub_map_id     BIGINT       NOT NULL REFERENCES sub_maps(sub_map_id),
    to_sub_map_id       BIGINT       NOT NULL REFERENCES sub_maps(sub_map_id),
    from_node_id        BIGINT       NOT NULL REFERENCES map_nodes(node_id),
    to_node_id          BIGINT       NOT NULL REFERENCES map_nodes(node_id),
    link_type           VARCHAR(24)  NOT NULL, -- ELEVATOR_TRANSFER, RAMP, CONVEYOR_HANDOVER, SUBMAP_BRIDGE
    transfer_cost_sec   INT          NOT NULL DEFAULT 15,
    carry_mode          VARCHAR(24)  NOT NULL DEFAULT 'POD_ONLY', -- POD_ONLY (bàn giao hàng), VEHICLE_CROSS (xe đi qua tầng)
    metadata            JSONB        NOT NULL DEFAULT '{}'::jsonb,
    UNIQUE (from_node_id, to_node_id)
);

-- Phân vùng nghiệp vụ (chuẩn hóa từ map_zone)
CREATE TABLE map_zones (
    zone_id             BIGINT       PRIMARY KEY,
    map_id              BIGINT       NOT NULL REFERENCES map_versions(map_id) ON DELETE CASCADE,
    zone_code           VARCHAR(64)  NOT NULL,
    zone_name           VARCHAR(128) NOT NULL,
    zone_type           VARCHAR(32)  NOT NULL, -- STORAGE, CHARGING, QUEUE, ALLEY_HUTONG, REST, WAITING, PS_AISLE, DOOR_ZONE
    priority            INT          NOT NULL DEFAULT 0,
    queue_limit_enabled BOOLEAN      NOT NULL DEFAULT FALSE,
    max_vehicles        INT          NOT NULL DEFAULT 1, -- Giới hạn số xe đồng thời trong vùng
    door_type           VARCHAR(24)  NULL,               -- FIRE_DOOR, AUTO_DOOR, ELEVATOR_DOOR
    unload_policy       VARCHAR(16)  NOT NULL DEFAULT 'OPTIONAL',
    aisle_face_dirs     JSONB        NULL,               -- Hướng mở làn kho shuttle 4 hướng
    metadata            JSONB        NOT NULL DEFAULT '{}'::jsonb,
    UNIQUE (map_id, zone_code)
);

-- Bảng liên kết N-N giữa Zone và Node (loại bỏ cột CSV `nodes` ở Hà Đồ cũ)
CREATE TABLE map_zone_nodes (
    zone_id             BIGINT       NOT NULL REFERENCES map_zones(zone_id) ON DELETE CASCADE,
    node_id             BIGINT       NOT NULL REFERENCES map_nodes(node_id) ON DELETE CASCADE,
    seq_order           INT          NOT NULL DEFAULT 0, -- Thứ tự sâu trong làn lưu trữ / hàng đợi
    is_release_point    BOOLEAN      NOT NULL DEFAULT FALSE,
    PRIMARY KEY (zone_id, node_id)
);
CREATE INDEX idx_map_zone_nodes_node ON map_zone_nodes(node_id);

-- Trạm làm việc & điểm bàn giao thiết bị (chuẩn hóa từ map_station)
CREATE TABLE map_stations (
    station_id          BIGINT       PRIMARY KEY,
    map_id              BIGINT       NOT NULL REFERENCES map_versions(map_id) ON DELETE CASCADE,
    station_code        VARCHAR(64)  NOT NULL,
    station_name        VARCHAR(128) NOT NULL,
    station_type        VARCHAR(32)  NOT NULL, -- GENERAL, ROBOT_ARM, BOX_LINE, PALLET_LINE, ELEVATOR_PORT, FOLDER_PALLET, CHECK_STATION
    work_mode           VARCHAR(32)  NOT NULL DEFAULT 'BIDIRECTIONAL', -- INBOUND, OUTBOUND, PICKING, BIDIRECTIONAL
    buffer_capacity     INT          NOT NULL DEFAULT 1,
    max_concurrent_tasks INT         NOT NULL DEFAULT 5,
    robot_approach_deg  NUMERIC(6,2) NULL,
    work_face_deg       NUMERIC(6,2) NULL,
    work_height_mm      INT          NULL,
    peer_station_id     BIGINT       NULL REFERENCES map_stations(station_id), -- Trạm đối ứng bàn giao liên tầng
    carry_mode          VARCHAR(24)  NOT NULL DEFAULT 'POD_ONLY',
    bound_equipment_id  VARCHAR(64)  NULL, -- ID thiết bị cố định gắn trạm (Elevator/Conveyor/Arm)
    is_enabled          BOOLEAN      NOT NULL DEFAULT TRUE,
    interactive_status  VARCHAR(24)  NOT NULL DEFAULT 'READY', -- READY, READY_LOAD, READY_UNLOAD, LOAD_DONE, UNLOAD_DONE
    metadata            JSONB        NOT NULL DEFAULT '{}'::jsonb,
    UNIQUE (map_id, station_code)
);

CREATE TABLE map_station_nodes (
    station_id          BIGINT       NOT NULL REFERENCES map_stations(station_id) ON DELETE CASCADE,
    node_id             BIGINT       NOT NULL REFERENCES map_nodes(node_id) ON DELETE CASCADE,
    role                VARCHAR(24)  NOT NULL DEFAULT 'WORK_POINT', -- WORK_POINT, ENTRY_POINT, EXIT_POINT
    PRIMARY KEY (station_id, node_id)
);

CREATE TABLE map_station_wait_zones (
    station_id          BIGINT       NOT NULL REFERENCES map_stations(station_id) ON DELETE CASCADE,
    zone_id             BIGINT       NOT NULL REFERENCES map_zones(zone_id) ON DELETE CASCADE,
    priority            INT          NOT NULL DEFAULT 0,
    PRIMARY KEY (station_id, zone_id)
);

-- Vùng/Đoạn kiểm soát giao thông độc quyền (chuẩn hóa từ bảng `segment`)
CREATE TABLE traffic_segments (
    segment_id          BIGINT       PRIMARY KEY,
    map_id              BIGINT       NOT NULL REFERENCES map_versions(map_id) ON DELETE CASCADE,
    segment_code        VARCHAR(64)  NOT NULL,
    segment_name        VARCHAR(128) NOT NULL,
    lock_policy         VARCHAR(24)  NOT NULL DEFAULT 'MUTEX', -- MUTEX (1 xe), CAPACITY_N (N xe), DIRECTIONAL (1 chiều)
    max_occupancy       INT          NOT NULL DEFAULT 1,
    is_external_managed BOOLEAN      NOT NULL DEFAULT FALSE,   -- Cho phép WMS/PLC bên ngoài giữ khóa đoạn
    UNIQUE (map_id, segment_code)
);

CREATE TABLE traffic_segment_nodes (
    segment_id          BIGINT       NOT NULL REFERENCES traffic_segments(segment_id) ON DELETE CASCADE,
    node_id             BIGINT       NOT NULL REFERENCES map_nodes(node_id) ON DELETE CASCADE,
    PRIMARY KEY (segment_id, node_id)
);

-- Vùng an toàn liên động cửa / nút dừng khẩn cấp (chuẩn hóa từ safe_area_info)
CREATE TABLE safe_areas (
    safe_area_id        BIGINT       PRIMARY KEY,
    map_id              BIGINT       NOT NULL REFERENCES map_versions(map_id) ON DELETE CASCADE,
    area_code           VARCHAR(64)  NOT NULL,
    area_name           VARCHAR(128) NOT NULL,
    area_type           VARCHAR(24)  NOT NULL DEFAULT 'SAFETY_INTERLOCK', -- SAFETY_INTERLOCK, ANDON_LIGHT_ZONE
    stop_timeout_sec    INT          NOT NULL DEFAULT 30,
    stop_policy         JSONB        NOT NULL DEFAULT '{}'::jsonb, -- {agv_mode, shuttle_mode, elevator_mode}
    floor_polygon_rules JSONB        NOT NULL DEFAULT '[]'::jsonb, -- Danh sách node/vùng thuộc từng tầng
    UNIQUE (map_id, area_code)
);

-- Mốc định vị SLAM / Phản quang / QR (kế thừa map_landmark)
CREATE TABLE map_landmarks (
    landmark_id         BIGINT       PRIMARY KEY,
    sub_map_id          BIGINT       NOT NULL REFERENCES sub_maps(sub_map_id) ON DELETE CASCADE,
    landmark_type       VARCHAR(24)  NOT NULL, -- REFLECTOR_PILLAR, REFLECTOR_TAPE, QR_MARKER, APRILTAG
    code_value          VARCHAR(64)  NULL,
    pose                JSONB        NOT NULL, -- {x, y, z, rx, ry, rz}
    geometry_params     JSONB        NOT NULL DEFAULT '{}'::jsonb
);
```

---

## 4. Miền 2: Đội Xe Đa Chủng Loại, Container & Kết Nối Thiết Bị (DAL / PLC)

Schema `fleet_dal_db` (chia ranh giới sở hữu giữa **`fleet-dispatch-service`** và **`device-gateway`**):

```sql
-- ============================================================================
-- SCHEMA 2: FLEET, CONTAINER & DEVICE ABSTRACTION LAYER (fleet_dal_db)
-- ============================================================================

-- Hồ sơ kỹ thuật mẫu thiết bị (thay thế file yaml cứng tes-device_model.yaml)
CREATE TABLE device_models (
    model_id            VARCHAR(64)  PRIMARY KEY,
    vendor              VARCHAR(64)  NOT NULL, -- MEGVII, HIKROBOT, QUICKTRON, SIEMENS, MITSUBISHI, CUSTOM
    device_category     VARCHAR(24)  NOT NULL, -- MOBILE_ROBOT, STATIONARY_EQUIPMENT
    device_class        VARCHAR(32)  NOT NULL, -- S_AGV, T_AGV, PALLET_SHUTTLE, FORKLIFT_AMR, ELEVATOR, PALLET_LINE, AUTO_DOOR, SAFE_DOOR, FOLDER_PALLET, ROBOT_ARM, THREE_COLOR_LIGHT, SENSOR
    protocol_family     VARCHAR(32)  NOT NULL, -- VDA5050_V2, MEGVII_STD, S7_PLC, MODBUS_TCP, SLMP_PLC, OPC_UA, HTTP_WEBHOOK
    length_mm           INT          NOT NULL DEFAULT 0,
    width_mm            INT          NOT NULL DEFAULT 0,
    height_mm           INT          NOT NULL DEFAULT 0,
    turning_radius_mm   INT          NOT NULL DEFAULT 0,
    max_load_kg         NUMERIC(8,2) NOT NULL DEFAULT 0,
    max_lift_height_mm  INT          NOT NULL DEFAULT 0,
    capabilities        JSONB        NOT NULL DEFAULT '{}'::jsonb -- {can_cross_floor, can_rotate_pod, battery_min_pct, battery_full_pct}
);

-- Nhóm vận lực (kế thừa robot_group)
CREATE TABLE fleet_groups (
    group_id            VARCHAR(64)  PRIMARY KEY,
    region_id           VARCHAR(32)  NOT NULL,
    group_name          VARCHAR(128) NOT NULL,
    group_type          VARCHAR(32)  NOT NULL, -- AGV_POOL, SHUTTLE_POOL, ELEVATOR_POOL
    allowed_layout_ids  JSONB        NOT NULL DEFAULT '[]'::jsonb, -- Loại container được phép chở
    blocked_layout_ids  JSONB        NOT NULL DEFAULT '[]'::jsonb, -- Loại container không được chui qua
    is_active           BOOLEAN      NOT NULL DEFAULT TRUE,
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE TABLE fleet_group_zones (
    group_id            VARCHAR(64)  NOT NULL REFERENCES fleet_groups(group_id) ON DELETE CASCADE,
    zone_id             BIGINT       NOT NULL, -- Tham chiếu logic tới map_db.map_zones
    relation_type       VARCHAR(24)  NOT NULL, -- WORK_AREA, TRANSFER_ZONE, CHARGE_ZONE, REST_ZONE
    PRIMARY KEY (group_id, zone_id, relation_type)
);

-- Thực thể thiết bị hợp nhất (chuẩn hóa từ `robot` trong tes và `device` trong hub_connecter)
CREATE TABLE devices (
    device_id           VARCHAR(64)  PRIMARY KEY,
    device_sn           VARCHAR(64)  NOT NULL UNIQUE,
    external_device_id  VARCHAR(64)  NULL,     -- Mã thiết bị từ hệ thống ngoài (outside_robot_id)
    warehouse_id        VARCHAR(32)  NOT NULL,
    region_id           VARCHAR(32)  NOT NULL,
    model_id            VARCHAR(64)  NOT NULL REFERENCES device_models(model_id),
    group_id            VARCHAR(64)  NULL REFERENCES fleet_groups(group_id),
    execution_mode      VARCHAR(16)  NOT NULL DEFAULT 'REAL',      -- REAL, SIMULATOR
    -- Trạng thái hành chính & vận hành (lưu bền vững)
    admin_status        VARCHAR(16)  NOT NULL DEFAULT 'ENABLED',   -- ENABLED, DISABLED, MAINTENANCE
    operating_mode      VARCHAR(16)  NOT NULL DEFAULT 'AUTOMATIC', -- AUTOMATIC, MANUAL, LEARN, RESCUE, DEBUG
    online_status       VARCHAR(16)  NOT NULL DEFAULT 'OFFLINE',   -- ONLINE, OFFLINE
    dispatch_state      VARCHAR(24)  NOT NULL DEFAULT 'IDLE',      -- IDLE, BUSY, CHARGING, HOMING, ERROR, SAFE_STOPPED
    pause_state         VARCHAR(16)  NOT NULL DEFAULT 'RUNNING',   -- RUNNING, PAUSED, SAFE_STOPPING
    -- Khóa sở hữu nghiệp vụ
    lock_owner_type     VARCHAR(16)  NULL, -- NULL, SYSTEM_RCS, WCS, MANUAL_SUPER
    lock_owner_ref      VARCHAR(64)  NULL, -- task_id / step_id / operator_id
    auto_to_rest        BOOLEAN      NOT NULL DEFAULT TRUE,
    -- Vị trí checkpoint mới nhất (tọa độ 10Hz nằm ở Redis)
    last_sub_map_id     BIGINT       NULL,
    last_node_code      VARCHAR(64)  NULL,
    last_floor_z        INT          NOT NULL DEFAULT 1,
    battery_soc         SMALLINT     NULL,
    last_full_charge_at TIMESTAMPTZ  NULL,
    map_version_loaded  VARCHAR(64)  NOT NULL DEFAULT '',
    firmware_version    VARCHAR(64)  NOT NULL DEFAULT '',
    ext_attributes      JSONB        NOT NULL DEFAULT '{}'::jsonb,
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_devices_region_state ON devices(region_id, online_status, dispatch_state);
CREATE INDEX idx_devices_group        ON devices(group_id) WHERE admin_status = 'ENABLED';

-- Quan hệ thiết bị hoạt động trên nhiều tầng / sub-map (loại bỏ CSV `sub_map_ids`)
CREATE TABLE device_sub_maps (
    device_id           VARCHAR(64)  NOT NULL REFERENCES devices(device_id) ON DELETE CASCADE,
    sub_map_id          BIGINT       NOT NULL,
    PRIMARY KEY (device_id, sub_map_id)
);

-- Cấu hình kết nối tầng DAL (chuẩn hóa từ `hub_connecter.device`)
CREATE TABLE device_endpoints (
    device_id           VARCHAR(64)  PRIMARY KEY REFERENCES devices(device_id) ON DELETE CASCADE,
    connect_mode        VARCHAR(16)  NOT NULL, -- SERVER (device gọi vào hub), CLIENT (hub chủ động nối PLC/device)
    transport_type      VARCHAR(24)  NOT NULL, -- MQTT, TCP, TLS, S7, MODBUS_TCP, SLMP, OPC_UA, HTTP
    host_ip             VARCHAR(64)  NOT NULL DEFAULT '',
    port                INT          NOT NULL DEFAULT 0,
    protocol_version    VARCHAR(32)  NOT NULL DEFAULT '',
    owner_gateway_host  VARCHAR(64)  NULL,     -- Instance device-gateway đang giữ kết nối
    conn_params         JSONB        NOT NULL DEFAULT '{}'::jsonb, -- {rack, slot, slave_id, read_interval_ms, timeout_ms, tls_cert}
    updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_endpoints_gateway ON device_endpoints(owner_gateway_host, connect_mode);

-- Định nghĩa bộ điều khiển PLC và bảng ánh xạ thanh ghi động (thay JSON dài trong hub_config + plc_info)
CREATE TABLE plc_controllers (
    plc_id              VARCHAR(64)  PRIMARY KEY,
    plc_name            VARCHAR(128) NOT NULL,
    plc_model           VARCHAR(32)  NOT NULL, -- S7-1200, S7-1500, S7-SMART, MITSUBISHI_Q, MODBUS_GENERIC
    protocol            VARCHAR(24)  NOT NULL, -- S7, MODBUS_TCP, SLMP, HTTP_BRIDGE
    host_ip             VARCHAR(64)  NOT NULL,
    port                INT          NOT NULL,
    rack                SMALLINT     NOT NULL DEFAULT 0,
    slot                SMALLINT     NOT NULL DEFAULT 1,
    poll_interval_ms    INT          NOT NULL DEFAULT 500,
    timeout_ms          INT          NOT NULL DEFAULT 1000,
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE TABLE plc_register_mappings (
    mapping_id          BIGINT       PRIMARY KEY,
    plc_id              VARCHAR(64)  NOT NULL REFERENCES plc_controllers(plc_id) ON DELETE CASCADE,
    device_id           VARCHAR(64)  NOT NULL REFERENCES devices(device_id) ON DELETE CASCADE,
    signal_name         VARCHAR(64)  NOT NULL, -- VD: getCurrentLayer, haveCargo, setWorkID, setWCSLifeCounter
    direction           VARCHAR(12)  NOT NULL, -- READ, WRITE, READ_WRITE
    db_or_area          VARCHAR(32)  NOT NULL, -- VD: DB100, HOLDING_REG, COIL, D_REG
    address_offset      INT          NOT NULL, -- VD: 12288..12384
    data_type           VARCHAR(16)  NOT NULL, -- BIT, INT16, UINT16, INT32, FLOAT32, STRING
    bit_index           SMALLINT     NULL,
    scale_factor        NUMERIC(10,4) NOT NULL DEFAULT 1.0,
    UNIQUE (plc_id, device_id, signal_name)
);

-- Quy cách & Thực thể Container/Pallet/Kệ (chuẩn hóa từ pod_layout, frame, pod_log)
CREATE TABLE container_layouts (
    layout_id           VARCHAR(32)  PRIMARY KEY,
    warehouse_id        VARCHAR(32)  NOT NULL,
    layout_name         VARCHAR(64)  NOT NULL,
    container_type      VARCHAR(32)  NOT NULL, -- AGV_SHELF, PALLET, PALLET_SUPPORT, CAGE_TROLLEY, TOTE_BIN
    length_mm           INT          NOT NULL,
    width_mm            INT          NOT NULL,
    height_mm           INT          NOT NULL,
    has_legs            BOOLEAN      NOT NULL DEFAULT FALSE,
    need_scan_on_lift   BOOLEAN      NOT NULL DEFAULT FALSE,
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE TABLE containers (
    container_id        VARCHAR(64)  PRIMARY KEY, -- pod_id / frame_id
    warehouse_id        VARCHAR(32)  NOT NULL,
    layout_id           VARCHAR(32)  NOT NULL REFERENCES container_layouts(layout_id),
    barcode             VARCHAR(64)  NULL,
    position_type       VARCHAR(24)  NOT NULL DEFAULT 'ON_NODE', -- ON_NODE, ON_DEVICE, ON_CONVEYOR, ON_CONTAINER, VIRTUAL
    current_sub_map_id  BIGINT       NULL,
    current_node_code   VARCHAR(64)  NULL,
    carrier_device_id   VARCHAR(64)  NULL REFERENCES devices(device_id),
    parent_container_id VARCHAR(64)  NULL REFERENCES containers(container_id),
    slot_index          SMALLINT     NOT NULL DEFAULT 0, -- basket_index / stack z-index
    heading_deg         NUMERIC(6,2) NOT NULL DEFAULT 0,
    fork_mode           VARCHAR(16)  NOT NULL DEFAULT 'BLIND', -- BARCODE_GUIDED, BLIND
    weight_kg           NUMERIC(8,2) NULL,
    lock_status         VARCHAR(16)  NOT NULL DEFAULT 'FREE',  -- FREE, PRE_LOCKED, LOCKED
    locked_by_task_id   BIGINT       NULL,
    is_active           BOOLEAN      NOT NULL DEFAULT TRUE,
    placed_at           TIMESTAMPTZ  NULL,
    metadata            JSONB        NOT NULL DEFAULT '{}'::jsonb,
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_containers_node    ON containers(current_node_code) WHERE is_active = TRUE;
CREATE INDEX idx_containers_carrier ON containers(carrier_device_id) WHERE carrier_device_id IS NOT NULL;
CREATE INDEX idx_containers_barcode ON containers(barcode) WHERE barcode IS NOT NULL;

CREATE TABLE container_events (
    event_id            BIGINT       PRIMARY KEY,
    container_id        VARCHAR(64)  NOT NULL,
    event_type          VARCHAR(32)  NOT NULL, -- REGISTERED, LIFTED, DROPPED, MOVED, TRANSFERRED, UNREGISTERED
    task_id             BIGINT       NULL,
    device_id           VARCHAR(64)  NULL,
    from_node_code      VARCHAR(64)  NULL,
    to_node_code        VARCHAR(64)  NULL,
    trace_id            VARCHAR(64)  NULL,
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW()
); -- Khuyến nghị PARTITION BY RANGE (created_at) theo tháng
```

---

## 5. Miền 3: Quản Lý Order / Task / Step / Command & Outbox

Schema `orchestrator_db` (thuộc sở hữu của **`order-task-orchestrator`**):

```sql
-- ============================================================================
-- SCHEMA 3: ORDER, TASK, STEP, COMMAND & HANDOVER (orchestrator_db)
-- ============================================================================

CREATE TABLE tasks (
    task_id             BIGINT       PRIMARY KEY,
    warehouse_id        VARCHAR(32)  NOT NULL,
    region_id           VARCHAR(32)  NOT NULL,
    request_id          VARCHAR(64)  NOT NULL, -- Khóa chống trùng lặp (Idempotency Key) từ WMS/WES
    client_code         VARCHAR(32)  NOT NULL, -- WMS, WES, EOMS_SUPER, PLUGIN
    biz_order_id        VARCHAR(64)  NOT NULL DEFAULT '', -- Mã đơn nghiệp vụ bên ngoài
    biz_type            VARCHAR(32)  NOT NULL DEFAULT '', -- INBOUND, OUTBOUND, PICK_RETURN, EMPTY_PALLET, RELOCATION
    group_code          VARCHAR(64)  NOT NULL DEFAULT '', -- Mã lô/wave nhiệm vụ
    task_type           VARCHAR(32)  NOT NULL, -- MOVE_POD, MOVE_ROBOT, SCAN_POD, CHARGE, CHANGE_FLOOR, LOCK_ZONE, EXTERNAL_WORK
    status              VARCHAR(24)  NOT NULL DEFAULT 'INIT', -- INIT, PENDING, IN_PROGRESS, PAUSED, CANCELING, SUCCEEDED, FAILED, CANCELED
    priority            INT          NOT NULL DEFAULT 50,
    -- Mục tiêu nguồn & đích
    target_group_id     VARCHAR(64)  NULL,
    assigned_device_id  VARCHAR(64)  NULL,
    container_id        VARCHAR(64)  NULL,
    src_storage_node    VARCHAR(64)  NULL,
    dst_type            VARCHAR(24)  NOT NULL DEFAULT 'NODE', -- NODE, STORAGE, ZONE, STATION, AISLE
    dst_ref_code        VARCHAR(64)  NOT NULL DEFAULT '',
    dst_sub_map_id      BIGINT       NULL,
    unload_at_dst       BOOLEAN      NOT NULL DEFAULT TRUE,
    pod_face_deg        NUMERIC(6,2) NULL,
    robot_face_deg      NUMERIC(6,2) NULL,
    turn_policy         VARCHAR(16)  NOT NULL DEFAULT 'ASYNC', -- ASYNC, SYNC, NO_ROTATE_POD
    carry_mode          VARCHAR(24)  NOT NULL DEFAULT 'POD_TRANSFER', -- POD_TRANSFER, VEHICLE_CROSS_FLOOR
    charge_target_soc   SMALLINT     NULL,
    callback_url        VARCHAR(256) NULL,
    error_code          VARCHAR(32)  NULL,
    error_message       VARCHAR(512) NULL,
    fail_count          SMALLINT     NOT NULL DEFAULT 0,
    eta_seconds         INT          NULL,
    extra_params        JSONB        NOT NULL DEFAULT '{}'::jsonb,
    ready_at            TIMESTAMPTZ  NULL,
    started_at          TIMESTAMPTZ  NULL,
    finished_at         TIMESTAMPTZ  NULL,
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    UNIQUE (client_code, request_id)
);
CREATE INDEX idx_tasks_active_status ON tasks(region_id, status, priority DESC, created_at)
    WHERE status IN ('INIT', 'PENDING', 'IN_PROGRESS', 'PAUSED', 'CANCELING');
CREATE INDEX idx_tasks_biz_order     ON tasks(biz_order_id, created_at);
CREATE INDEX idx_tasks_container     ON tasks(container_id, created_at);

CREATE TABLE task_dependencies (
    task_id             BIGINT       NOT NULL REFERENCES tasks(task_id) ON DELETE CASCADE,
    depends_on_task_id  BIGINT       NOT NULL REFERENCES tasks(task_id) ON DELETE CASCADE,
    dep_type            VARCHAR(24)  NOT NULL DEFAULT 'FINISH_TO_START', -- FINISH_TO_START, RELEASE_DST_ON_PICK
    is_released         BOOLEAN      NOT NULL DEFAULT FALSE,
    released_at         TIMESTAMPTZ  NULL,
    PRIMARY KEY (task_id, depends_on_task_id)
);

-- Phân rã Task thành đồ thị bước thực thi theo từng thiết bị (Step DAG)
CREATE TABLE steps (
    step_id             BIGINT       PRIMARY KEY,
    task_id             BIGINT       NOT NULL REFERENCES tasks(task_id) ON DELETE CASCADE,
    step_seq            INT          NOT NULL,
    step_type           VARCHAR(32)  NOT NULL, -- MOVE_ROBOT, CARRY_POD, CALL_ELEVATOR, ELEVATOR_MOVE, CONVEYOR_TRANSFER, CHARGE, SWITCH_MAP
    status              VARCHAR(24)  NOT NULL DEFAULT 'INIT', -- INIT, READY, ASSIGNED, IN_PROGRESS, SUCCEEDED, FAILED, CANCELED
    priority            INT          NOT NULL DEFAULT 50,
    required_device_class VARCHAR(32) NOT NULL DEFAULT '',
    required_group_id   VARCHAR(64)  NULL,
    assigned_device_id  VARCHAR(64)  NULL,
    can_be_preempted    BOOLEAN      NOT NULL DEFAULT FALSE, -- Cho phép cướp/đổi xe khác trước khi nâng hàng
    is_final_step       BOOLEAN      NOT NULL DEFAULT FALSE,
    container_id        VARCHAR(64)  NULL,
    src_node_code       VARCHAR(64)  NULL,
    dst_type            VARCHAR(24)  NOT NULL DEFAULT 'NODE',
    dst_ref_code        VARCHAR(64)  NOT NULL DEFAULT '',
    from_sub_map_id     BIGINT       NULL,
    to_sub_map_id       BIGINT       NULL,
    unload_pod          BOOLEAN      NOT NULL DEFAULT FALSE,
    pod_face_deg        NUMERIC(6,2) NULL,
    device_face_deg     NUMERIC(6,2) NULL,
    retry_count         SMALLINT     NOT NULL DEFAULT 0,
    max_retries         SMALLINT     NOT NULL DEFAULT 1,
    error_code          VARCHAR(32)  NULL,
    error_message       VARCHAR(512) NULL,
    extra_params        JSONB        NOT NULL DEFAULT '{}'::jsonb,
    ready_at            TIMESTAMPTZ  NULL,
    started_at          TIMESTAMPTZ  NULL,
    finished_at         TIMESTAMPTZ  NULL,
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_steps_task_seq ON steps(task_id, step_seq);
CREATE INDEX idx_steps_device   ON steps(assigned_device_id, status);

CREATE TABLE step_dependencies (
    step_id             BIGINT       NOT NULL REFERENCES steps(step_id) ON DELETE CASCADE,
    depends_on_step_id  BIGINT       NOT NULL REFERENCES steps(step_id) ON DELETE CASCADE,
    dep_type            VARCHAR(24)  NOT NULL DEFAULT 'COMPLETION', -- COMPLETION, EVENT_TRIGGER (VD: thang đã tới tầng)
    is_satisfied        BOOLEAN      NOT NULL DEFAULT FALSE,
    PRIMARY KEY (step_id, depends_on_step_id)
);

-- Đồng bộ bàn giao giữa 2 trạm / liên tầng (kế thừa t_station_flow)
CREATE TABLE station_handovers (
    handover_id         BIGINT       PRIMARY KEY,
    task_id             BIGINT       NOT NULL REFERENCES tasks(task_id),
    container_id        VARCHAR(64)  NOT NULL,
    carry_mode          VARCHAR(24)  NOT NULL, -- POD_ONLY, VEHICLE_CROSS
    send_station_code   VARCHAR(64)  NOT NULL,
    recv_station_code   VARCHAR(64)  NOT NULL,
    send_step_id        BIGINT       NULL REFERENCES steps(step_id),
    recv_step_id        BIGINT       NULL REFERENCES steps(step_id),
    handover_state      VARCHAR(24)  NOT NULL DEFAULT 'CREATED', -- CREATED, SENDER_ARRIVED, SENDER_LOADED, TRANSFERRING, RECEIVER_READY, COMPLETED, ABORTED
    sender_arrived_at   TIMESTAMPTZ  NULL,
    sender_finished_at  TIMESTAMPTZ  NULL,
    receiver_arrived_at TIMESTAMPTZ  NULL,
    receiver_finished_at TIMESTAMPTZ NULL,
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

-- Lệnh nguyên tử gửi xuống Device Gateway (chuẩn hóa từ `command`)
CREATE TABLE device_commands (
    cmd_id              BIGINT       PRIMARY KEY,
    task_id             BIGINT       NULL,
    step_id             BIGINT       NULL,
    device_id           VARCHAR(64)  NOT NULL,
    package_id          VARCHAR(64)  NOT NULL, -- Nhóm lệnh di chuyển (orderId trong VDA 5050)
    package_seq         INT          NOT NULL, -- orderUpdateId tăng dần theo từng gói
    cmd_type            VARCHAR(32)  NOT NULL, -- NAVIGATE, LIFT, UNLOAD, ROTATE, CHARGE, ELEVATOR_WORK, PLC_WRITE, E_STOP, UNLOOP_AVOID
    is_unloop           BOOLEAN      NOT NULL DEFAULT FALSE,
    cmd_status          VARCHAR(24)  NOT NULL DEFAULT 'PENDING', -- PENDING, DISPATCHED, ACKED, EXECUTING, SUCCEEDED, FAILED, CANCELED, TIMEOUT
    timeout_sec         INT          NOT NULL DEFAULT 60,
    payload             JSONB        NOT NULL,
    response_payload    JSONB        NULL,
    error_code          VARCHAR(32)  NULL,
    error_reason        VARCHAR(512) NULL,
    sent_at             TIMESTAMPTZ  NULL,
    acked_at            TIMESTAMPTZ  NULL,
    finished_at         TIMESTAMPTZ  NULL,
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW()
); -- Khuyến nghị PARTITION BY RANGE (created_at) theo tuần/tháng, lưu trữ nóng 90 ngày (theo tes-clean.sql)
CREATE INDEX idx_cmd_device_status ON device_commands(device_id, cmd_status, created_at);
CREATE INDEX idx_cmd_step          ON device_commands(step_id);

-- Transactional Outbox đảm bảo gửi sự kiện MQ & Webhook WMS không mất gói (nâng cấp từ bảng `messages`)
CREATE TABLE outbox_events (
    event_id            BIGINT       PRIMARY KEY,
    aggregate_type      VARCHAR(32)  NOT NULL, -- TASK, STEP, CONTAINER, ALARM
    aggregate_id        VARCHAR(64)  NOT NULL,
    event_topic         VARCHAR(128) NOT NULL, -- Topic MQ hoặc Webhook target
    target_url          VARCHAR(256) NULL,
    payload             JSONB        NOT NULL,
    delivery_status     VARCHAR(16)  NOT NULL DEFAULT 'PENDING', -- PENDING, SENT, RETRYING, DEAD_LETTER
    retry_count         SMALLINT     NOT NULL DEFAULT 0,
    next_retry_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    last_response       VARCHAR(512) NULL,
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_outbox_pending ON outbox_events(delivery_status, next_retry_at)
    WHERE delivery_status IN ('PENDING', 'RETRYING');
```

---

## 6. Miền 4: Khóa Vùng Giao Thông, Giải Deadlock & An Toàn

Schema `traffic_ops_db` (lưu checkpoint & audit của **`traffic-routing-engine`**, kết hợp khóa nóng trên Redis/RAM):

```sql
-- ============================================================================
-- SCHEMA 4: TRAFFIC LOCKS, DEADLOCK RESOLUTION & SAFETY (traffic_ops_db)
-- ============================================================================

-- Lịch sử & trạng thái khóa tài nguyên giao thông (Segment / Zone / External Lock)
CREATE TABLE traffic_reservations (
    reservation_id      BIGINT       PRIMARY KEY,
    region_id           VARCHAR(32)  NOT NULL,
    sub_map_id          BIGINT       NOT NULL,
    resource_type       VARCHAR(24)  NOT NULL, -- NODE, EDGE, SEGMENT, ZONE, STATION
    resource_code       VARCHAR(64)  NOT NULL,
    holder_type         VARCHAR(16)  NOT NULL, -- DEVICE, EXTERNAL_WMS, SAFE_AREA, MANUAL_ADMIN
    holder_id           VARCHAR(64)  NOT NULL,
    lock_mode           VARCHAR(16)  NOT NULL DEFAULT 'EXCLUSIVE', -- EXCLUSIVE, SHARED_DIRECTIONAL
    fencing_token       BIGINT       NOT NULL, -- Số đơn điệu chống split-brain khi failover
    state               VARCHAR(16)  NOT NULL DEFAULT 'ACTIVE',    -- ACTIVE, RELEASED, EXPIRED
    acquired_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    expires_at          TIMESTAMPTZ  NULL,
    released_at         TIMESTAMPTZ  NULL
);
-- Ràng buộc 1 tài nguyên EXCLUSIVE chỉ có tối đa 1 bản ghi ACTIVE tại mọi thời điểm
CREATE UNIQUE INDEX uniq_active_exclusive_lock
    ON traffic_reservations(region_id, resource_type, resource_code)
    WHERE state = 'ACTIVE' AND lock_mode = 'EXCLUSIVE';
CREATE INDEX idx_reservations_holder ON traffic_reservations(holder_id) WHERE state = 'ACTIVE';

-- Checkpoint trạng thái điều hướng phục vụ khôi phục nhanh sau restart (nâng cấp từ t_navi)
CREATE TABLE navigation_checkpoints (
    device_id           VARCHAR(64)  PRIMARY KEY,
    region_id           VARCHAR(32)  NOT NULL,
    sub_map_id          BIGINT       NOT NULL,
    map_version         INT          NOT NULL,
    cur_node_code       VARCHAR(64)  NOT NULL,
    cur_theta_deg       NUMERIC(6,2) NOT NULL DEFAULT 0,
    pod_theta_deg       NUMERIC(6,2) NULL,
    dst_node_code       VARCHAR(64)  NULL,
    reserved_nodes      JSONB        NOT NULL DEFAULT '[]'::jsonb, -- Đoạn đã khóa cho robot
    planned_path        JSONB        NOT NULL DEFAULT '[]'::jsonb, -- Toàn bộ lộ trình dự kiến
    blocked_by_device   VARCHAR(64)  NULL,
    active_loop_id      BIGINT       NULL,
    updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

-- Nhật ký phát hiện & giải vòng lặp kẹt xe (chuẩn hóa từ t_navi_loop + t_navi_avoid)
CREATE TABLE deadlock_loops (
    loop_id             BIGINT       PRIMARY KEY,
    region_id           VARCHAR(32)  NOT NULL,
    sub_map_id          BIGINT       NOT NULL,
    loop_signature      VARCHAR(256) NOT NULL, -- Hash tập robot tham gia vòng lặp
    loop_type           VARCHAR(24)  NOT NULL, -- ZONE_AVOID, CYCLIC_DEADLOCK, HEAD_ON_CONFLICT
    involved_devices    JSONB        NOT NULL, -- [{device_id, node_code, target_node}]
    resolution_strategy VARCHAR(64)  NOT NULL DEFAULT '',
    status              VARCHAR(16)  NOT NULL DEFAULT 'DETECTED', -- DETECTED, RESOLVING, RESOLVED, FAILED
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    resolved_at         TIMESTAMPTZ  NULL
);

CREATE TABLE avoidance_plans (
    avoid_id            BIGINT       PRIMARY KEY,
    loop_id             BIGINT       NOT NULL REFERENCES deadlock_loops(loop_id) ON DELETE CASCADE,
    device_id           VARCHAR(64)  NOT NULL,
    avoid_path_nodes    JSONB        NOT NULL, -- Danh sách node né tránh
    auto_resume         BOOLEAN      NOT NULL DEFAULT TRUE,
    status              VARCHAR(16)  NOT NULL DEFAULT 'PLANNED', -- PLANNED, EXECUTING, COMPLETED, FAILED
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

-- Trạng thái khóa liên động vùng an toàn (tách runtime state ra khỏi định nghĩa tĩnh safe_areas)
CREATE TABLE safe_area_locks (
    safe_area_id        BIGINT       PRIMARY KEY,
    is_locked           BOOLEAN      NOT NULL DEFAULT FALSE,
    trigger_source      VARCHAR(64)  NULL, -- SAFE_DOOR_PLC_01, OPERATOR_ADMIN
    stopped_devices     JSONB        NOT NULL DEFAULT '[]'::jsonb,
    pending_stop_devices JSONB       NOT NULL DEFAULT '[]'::jsonb,
    locked_at           TIMESTAMPTZ  NULL,
    unlocked_at         TIMESTAMPTZ  NULL,
    updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

-- Sự cố hợp nhất thiết bị & hệ thống (chuẩn hóa từ `abnormal` + `device_error`)
CREATE TABLE alarms (
    alarm_id            BIGINT       PRIMARY KEY,
    region_id           VARCHAR(32)  NOT NULL,
    source_type         VARCHAR(16)  NOT NULL, -- DEVICE, PLC, SYSTEM_TRAFFIC, SYSTEM_TASK
    severity            VARCHAR(16)  NOT NULL, -- INFO, WARNING, CRITICAL
    device_id           VARCHAR(64)  NULL,
    container_id        VARCHAR(64)  NULL,
    task_id             BIGINT       NULL,
    node_code           VARCHAR(64)  NULL,
    error_code          VARCHAR(64)  NOT NULL,
    error_message       VARCHAR(1024) NOT NULL,
    status              VARCHAR(16)  NOT NULL DEFAULT 'OPEN', -- OPEN, ACKNOWLEDGED, RESOLVED
    resolve_method      VARCHAR(24)  NULL, -- MANUAL, AUTO_HEARTBEAT, DEVICE_OFFLINE, TASK_CANCELED
    occurrence_count    INT          NOT NULL DEFAULT 1,
    log_extract_cmd_id  BIGINT       NULL,
    first_occurred_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    resolved_at         TIMESTAMPTZ  NULL,
    resolved_by         VARCHAR(64)  NULL
);
CREATE INDEX idx_alarms_open ON alarms(region_id, status, severity, first_occurred_at) WHERE status != 'RESOLVED';
```

---

## 7. Thiết Kế Redis In-Memory Keyspace & Chiến Lược Thời Gian Thực

Để đạt độ trễ khóa giao thông `< 20 ms` và tránh quá tải DB quan hệ (khắc phục điểm nghẽn `t_navi` + `t_navi_lock` ở Hà Đồ), toàn bộ trạng thái nóng được cấu trúc chặt chẽ trên Redis:

| Nhóm Dữ Liệu | Mẫu Redis Key | Kiểu Dữ Liệu | TTL | Mục Đích & Quy Tắc Truy Cập |
| :--- | :--- | :--- | :---: | :--- |
| **Leader Election (Traffic Engine)** | `rcs:traffic:leader:{region_id}` | String (`instance_id`) + Fencing Token | 5s (renew 1s) | Đảm bảo mỗi `region_id` chỉ có 1 Traffic Engine ghi khóa giao thông. |
| **Khóa Nút / Cạnh Thời Gian Thực** | `rcs:lock:node:{region_id}:{node_code}` | Hash (`holder`, `token`, `until_ms`, `dir`) | 30s (rolling) | Thực thi nguyên tử bằng **Lua Script** (kiểm tra tập `[node_1..node_k]` + `segment_i`, hoặc chiếm hết hoặc không chiếm gì — chống deadlock khóa nửa vời). |
| **Khóa Đoạn Giao Thông (Segment)** | `rcs:lock:seg:{region_id}:{segment_code}` | Hash (`holders_json`, `count`, `dir`) | 60s (rolling) | Hỗ trợ cả chế độ độc quyền (`MUTEX`) và cùng chiều tối đa $N$ xe (`CAPACITY_N`). |
| **Trạng Thái Tọa Độ Robot (5–10 Hz)** | `rcs:state:device:{device_id}` | Hash (`x`, `y`, `theta`, `node`, `sub_map`, `soc`, `load`, `ts`) | 60s | Nguồn đọc nhanh cho `fleet-dispatch` và `telemetry-replay-service`. |
| **Phiên & Lease Device Gateway** | `dal:gateway:alive:{instance_id}`<br/>`dal:lease:device:{device_sn}`<br/>`dal:session:device:{device_sn}` | String (`ts`)<br/>String (`instance_id`)<br/>Hash (`gateway`, `conn_id`) | 3s<br/>5s<br/>30s | Kế thừa mô hình `connecter-heartbeat:` của `hub-connecter`, tự động failover kết nối PLC khi node gateway chết. |
| **Cache Thanh Ghi PLC / Thang Nâng** | `dal:plc:state:{device_id}` | Hash (`layer`, `have_cargo`, `have_car`, `guard`, `life_cnt`, `ts`) | 10s | Kế thừa `tes:adapter:tes-elevator:robot_basic_info`, đọc nhanh trạng thái thang nâng không cần chờ vòng poll PLC. |
| **Monitor Focus Theo Client UI** | `mon:focus:{client_id}` | Hash (`region_id`, `sub_map_ids`, `layers`, `last_ping`) | 15s | Chỉ đẩy luồng 2D các tầng người dùng đang mở trên trình duyệt. |

### Chính Sách Lưu Trữ Vòng Đời Dữ Liệu (Retention Policy)
- **PostgreSQL / MySQL (OLTP):** Bảng `device_commands`, `container_events`, `alarms`, `outbox_events` phân vùng theo tháng, tự động lưu trữ/dọn dẹp dữ liệu `> 90 ngày` (tương thích chính sách `tes-clean.sql` của Hà Đồ).
- **TimescaleDB / InfluxDB (Telemetry & Replay):** Lưu dữ liệu 5 Hz (`trace_play`, `robot_status_duration`, `network_rtt`) trong **15–30 ngày** (kế thừa `telegraf-init.iql`), tự động downsample về mức tổng hợp theo giờ (`analyse_task`, `analyse_robot`) lưu trữ 1 năm.
- **OpenSearch / Elasticsearch (Execution Logs):** Index theo ngày `rcs-logs-YYYY.MM.DD`, lưu nóng 14 ngày, lưu ấm 30 ngày.
