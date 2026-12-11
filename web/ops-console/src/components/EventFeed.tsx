import type { PlatformEvent } from '../types/canonical';

interface Props {
  events: PlatformEvent[];
}

function fmtTime(iso: string): string {
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? '' : d.toLocaleTimeString('vi-VN', { hour12: false });
}

export function EventFeed({ events }: Props) {
  return (
    <section className="panel event-panel">
      <div className="panel-title">Nhật ký ACK &amp; An toàn ({events.length})</div>
      {events.length === 0 ? (
        <div className="empty">Chưa có sự kiện phản hồi nào.</div>
      ) : (
        <div className="event-list">
          {events.map((ev, idx) => {
            if (ev.kind === 'safety_result' && ev.safety) {
              const s = ev.safety;
              return (
                <div key={`s-${idx}-${ev.ts}`} className={`event-item ${s.complete ? 'ev-estop' : 'ev-err'}`}>
                  <div className="ev-head">
                    <strong>ZONE E-STOP · {s.zone}</strong>
                    <span>{fmtTime(ev.ts)}</span>
                  </div>
                  <div className="ev-body">
                    Dừng {s.stopped}/{s.total} thiết bị trong {s.elapsedMs}ms · Lý do: {s.reason}
                    {s.pending && s.pending.length > 0 ? ` · Chưa dừng: ${s.pending.join(', ')}` : ''}
                  </div>
                </div>
              );
            }
            if (ev.kind === 'ack' && ev.ack) {
              const a = ev.ack;
              return (
                <div key={`a-${idx}-${a.commandId}`} className={`event-item ${a.accepted ? 'ev-ok' : 'ev-err'}`}>
                  <div className="ev-head">
                    <strong>
                      {a.deviceId} · {a.accepted ? 'ACCEPTED' : 'REJECTED'}
                    </strong>
                    <span>{fmtTime(ev.ts)}</span>
                  </div>
                  <div className="ev-body">
                    cmd={a.commandId || '-'}
                    {a.reason ? ` · ${a.reason}` : ''}
                  </div>
                </div>
              );
            }
            return null;
          })}
        </div>
      )}
    </section>
  );
}
