import type { Device } from '../types/canonical';

interface Props {
  devices: Device[];
  selectedId: string | null;
  onSelect: (id: string) => void;
}

function badgeClass(online: boolean, status?: string): string {
  if (!online) return 'badge badge-offline';
  switch (status) {
    case 'IDLE':
      return 'badge badge-idle';
    case 'BUSY':
      return 'badge badge-busy';
    case 'ESTOP':
      return 'badge badge-estop';
    case 'ERROR':
      return 'badge badge-error';
    default:
      return 'badge badge-offline';
  }
}

export function DeviceList({ devices, selectedId, onSelect }: Props) {
  return (
    <aside className="panel sidebar">
      <div className="panel-title">
        <span>Thiết bị ({devices.length})</span>
      </div>
      {devices.length === 0 ? (
        <div className="empty">Chưa có thiết bị online trên bus MQTT.</div>
      ) : (
        <div className="device-list">
          {devices.map((d) => {
            const t = d.telemetry;
            const selected = d.ref.id === selectedId;
            return (
              <button
                key={d.ref.id}
                type="button"
                className={`device-card${selected ? ' selected' : ''}`}
                onClick={() => onSelect(d.ref.id)}
              >
                <div className="device-row">
                  <span className="device-id">
                    <span className={`dot ${d.online ? 'dot-on' : 'dot-off'}`} />
                    {d.ref.id}
                  </span>
                  <span className={badgeClass(d.online, t?.status)}>
                    {d.online ? (t?.status ?? 'ONLINE') : 'OFFLINE'}
                  </span>
                </div>
                <div className="device-meta">
                  <span className="tag">{d.ref.class.toUpperCase()}</span>
                  <span className="tag">{d.ref.zone}</span>
                  {t?.lifted && <span className="tag tag-load">CÓ HÀNG</span>}
                </div>
                {t && (
                  <div className="device-coords">
                    {d.ref.class === 'asrs'
                      ? `Y=${Math.round(t.yMm)}mm · Z=${Math.round(t.zMm ?? 0)}mm`
                      : `X=${Math.round(t.xMm)}mm · Y=${Math.round(t.yMm)}mm`}
                  </div>
                )}
                {t?.jobState && <div className="device-sub">Pha: {t.jobState}</div>}
                {t?.errorCode && <div className="device-err">Lỗi: {t.errorCode}</div>}
              </button>
            );
          })}
        </div>
      )}
    </aside>
  );
}
