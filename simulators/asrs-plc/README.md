# PLC Simulator (Siemens S7comm / DB999)

Bộ giả lập PLC kho tự động (AS/RS Gantry/Lifter) viết bằng **Go**, giao tiếp theo giao thức **Siemens S7comm (ISO-on-TCP)** với khối dữ liệu `DB999` (69 biến thuộc Nhóm I, II, III, IV, V — tổng 300 bytes), kèm **Scenario Engine (YAML)** và **Web Dashboard** trực quan.

## 1. Cấu trúc thư mục

- `cmd/plcsim/main.go`: Entry point khởi chạy S7 Server, PLC Scan Loop và Web UI.
- `config/`:
  - `simulator.yaml`: Cấu hình cổng S7 (`:102` / fallback `:1102`), cổng Web (`:8080`), chu kỳ quét, tốc độ trục Y/Z, thời gian giữ xung (`3s` Ack/Done, `2s` cảnh báo cổng, `1.5s` Clock timeout).
  - `db1_layout.json`: Ánh xạ toàn bộ 69 biến sang địa chỉ `DB999.DBX / DB999.DBW / DB999.DBD` (Gateway chỉ được ghi `Byte 0..15`, từ `Byte 16..299` là Read-Only).
  - `warehouse_layout.json`: Cấu hình hình học Nhóm III (`Number_Row`, `Number_Level`, `Positon_Rack_*`, `Positon_Level_Storage`, `Tolerance_Y/Z`) và trạng thái kệ mẫu.
  - `fault_codes.json`: Bảng mô tả bit lỗi/cảnh báo Nhóm V (`Error_W1..W4`, `Warning_W1..W3`).
  - `scenarios/*.yaml`: 13 kịch bản kiểm thử dựng sẵn.
- `internal/`: `config`, `db`, `s7adapter`, `plc`, `scenario`, `app`, `web`.
- `tests/`: Unit test máy trạng thái, kiểm thử toàn bộ kịch bản YAML và integration test qua thư viện client `robinson/gos7`.

## 2. Chạy bộ giả lập

```powershell
cd e:\Huy\Gateway_PLC_WMS\plc-simulator
go run ./cmd/plcsim
```

Tùy chọn override địa chỉ khi chạy:

```powershell
go run ./cmd/plcsim -s7-addr :1102 -web-addr :8080
```

Sau khi chạy:
- **Web Dashboard:** mở `http://localhost:8080`
- **S7 Server (`DB999`):** kết nối TCP tới cổng hiển thị trên log/giao diện (mặc định `:102`, tự chuyển sang `:1102` nếu `:102` đang bị chiếm).

## 3. Kết nối từ Gateway (Go `gos7`)

- Byte `0..15` (`PHAN MEM TO PLC`): Gateway được phép đọc/ghi (`AGWriteDB(999, 0, ...)`).
- Byte `16..299` (`PLC TO PHAN MEM`, `Dữ liệu vị trí kệ`, `Giám sát điện năng`, `Error/Warning`): Gateway **chỉ được đọc** (`AGReadDB(999, 16, ...)`); mọi lệnh ghi từ Gateway vào vùng này sẽ bị S7 Server từ chối với mã lỗi truy cập (`0x03`).
- Bảng địa chỉ DB999 được cấu hình linh hoạt qua `config/db1_layout.json`.

## 4. Chạy bộ kiểm thử

```powershell
cd e:\Huy\Gateway_PLC_WMS\plc-simulator
go test -v ./...
```
