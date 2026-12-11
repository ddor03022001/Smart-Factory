import { useEffect, useState } from 'react';
import type { CommandRequest, Device } from '../types/canonical';
import type { Point2D } from '../canvas/viewport';

interface Props {
  device: Device | null;
  pickedPoint: Point2D | null;
  busy: boolean;
  onSend: (deviceId: string, cmd: CommandRequest) => Promise<void>;
}

export function ControlPanel({ device, pickedPoint, busy, onSend }: Props) {
  // Shuttle MOVE form
  const [moveX, setMoveX] = useState('3000');
  const [moveY, setMoveY] = useState('1000');

  // AS/RS INBOUND/OUTBOUND form
  const [row, setRow] = useState('2');
  const [rack, setRack] = useState('1');
  const [level, setLevel] = useState('3');
  const [area, setArea] = useState('0');

  useEffect(() => {
    if (pickedPoint && device?.ref.class !== 'asrs') {
      setMoveX(String(Math.round(pickedPoint.x)));
      setMoveY(String(Math.round(pickedPoint.y)));
    }
  }, [pickedPoint, device?.ref.class]);

  if (!device) {
    return (
      <section className="panel control-panel">
        <div className="panel-title">Điều khiển thủ công</div>
        <div className="empty">Chọn 1 thiết bị bên trái hoặc trên bản đồ 2D.</div>
      </section>
    );
  }

  const isASRS = device.ref.class === 'asrs';
  const send = (cmd: CommandRequest) => void onSend(device.ref.id, cmd);

  return (
    <section className="panel control-panel">
      <div className="panel-title">
        <span>Điều khiển · {device.ref.id}</span>
        <span className="tag">{device.ref.class.toUpperCase()}</span>
      </div>

      {isASRS ? (
        <div className="control-group">
          <div className="field-grid">
            <label className="field">
              <span>Dãy (Row)</span>
              <input type="number" min={1} max={16} value={row} onChange={(e) => setRow(e.target.value)} />
            </label>
            <label className="field">
              <span>Kệ (Rack)</span>
              <select value={rack} onChange={(e) => setRack(e.target.value)}>
                <option value="1">1 (Trái)</option>
                <option value="2">2 (Phải)</option>
              </select>
            </label>
            <label className="field">
              <span>Tầng (Level)</span>
              <input type="number" min={1} max={16} value={level} onChange={(e) => setLevel(e.target.value)} />
            </label>
            <label className="field">
              <span>Cổng xuất (Area)</span>
              <select value={area} onChange={(e) => setArea(e.target.value)}>
                <option value="0">0 (Outfeed)</option>
                <option value="1">1 (Infeed)</option>
              </select>
            </label>
          </div>
          <div className="btn-row">
            <button
              type="button"
              className="btn btn-primary"
              disabled={busy}
              onClick={() =>
                send({
                  type: 'INBOUND',
                  params: { row: Number(row), rack: Number(rack), level: Number(level) },
                })
              }
            >
              INBOUND (Nhập)
            </button>
            <button
              type="button"
              className="btn btn-accent"
              disabled={busy}
              onClick={() =>
                send({
                  type: 'OUTBOUND',
                  params: {
                    row: Number(row),
                    rack: Number(rack),
                    level: Number(level),
                    area: Number(area),
                  },
                })
              }
            >
              OUTBOUND (Xuất)
            </button>
          </div>
          <div className="btn-row">
            <button type="button" className="btn btn-warn" disabled={busy} onClick={() => send({ type: 'CANCEL' })}>
              CANCEL lệnh
            </button>
            <a className="btn btn-ghost" href="http://localhost:8090" target="_blank" rel="noreferrer">
              Mở PLC Web :8090
            </a>
          </div>
        </div>
      ) : (
        <div className="control-group">
          <div className="field-grid">
            <label className="field">
              <span>Tọa độ X (mm)</span>
              <input type="number" step={100} value={moveX} onChange={(e) => setMoveX(e.target.value)} />
            </label>
            <label className="field">
              <span>Tọa độ Y (mm)</span>
              <input type="number" step={100} value={moveY} onChange={(e) => setMoveY(e.target.value)} />
            </label>
          </div>
          <div className="btn-row">
            <button
              type="button"
              className="btn btn-primary"
              disabled={busy}
              onClick={() => send({ type: 'MOVE', params: { x: Number(moveX), y: Number(moveY) } })}
            >
              MOVE tới (X, Y)
            </button>
            <button type="button" className="btn btn-warn" disabled={busy} onClick={() => send({ type: 'STOP' })}>
              STOP
            </button>
          </div>
          <div className="btn-row">
            <button
              type="button"
              className="btn btn-ghost"
              disabled={busy}
              onClick={() => send({ type: 'LIFT', params: { up: true } })}
            >
              LIFT UP (Nâng)
            </button>
            <button
              type="button"
              className="btn btn-ghost"
              disabled={busy}
              onClick={() => send({ type: 'LIFT', params: { up: false } })}
            >
              LIFT DOWN (Hạ)
            </button>
          </div>
        </div>
      )}

      <div className="divider" />
      <div className="btn-row">
        <button type="button" className="btn btn-danger" disabled={busy} onClick={() => send({ type: 'ESTOP' })}>
          ESTOP thiết bị
        </button>
        <button type="button" className="btn btn-ok" disabled={busy} onClick={() => send({ type: 'RESUME' })}>
          RESUME (Mở khóa)
        </button>
      </div>
    </section>
  );
}
