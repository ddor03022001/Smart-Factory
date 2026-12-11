import { useCallback, useEffect, useMemo, useState } from 'react';
import { APIError, fetchDevices, fetchEvents, sendCommand, triggerZoneEStop } from './api/client';
import { FactoryStage } from './canvas/FactoryStage';
import type { Point2D } from './canvas/viewport';
import { ControlPanel } from './components/ControlPanel';
import { DeviceList } from './components/DeviceList';
import { EventFeed } from './components/EventFeed';
import type { CommandRequest, Device, PlatformEvent } from './types/canonical';

export function App() {
  const [devices, setDevices] = useState<Device[]>([]);
  const [events, setEvents] = useState<PlatformEvent[]>([]);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [pickedPoint, setPickedPoint] = useState<Point2D | null>(null);
  const [apiOnline, setApiOnline] = useState(false);
  const [busy, setBusy] = useState(false);
  const [toast, setToast] = useState<{ kind: 'ok' | 'err'; text: string } | null>(null);

  const showToast = useCallback((kind: 'ok' | 'err', text: string) => {
    setToast({ kind, text });
  }, []);

  useEffect(() => {
    let active = true;
    const poll = async () => {
      try {
        const [devs, evs] = await Promise.all([fetchDevices(), fetchEvents()]);
        if (!active) return;
        setDevices(devs);
        setEvents(evs);
        setApiOnline(true);
        setSelectedId((prev) => prev ?? devs[0]?.ref.id ?? null);
      } catch {
        if (active) setApiOnline(false);
      }
    };
    void poll();
    const id = window.setInterval(() => void poll(), 200);
    return () => {
      active = false;
      window.clearInterval(id);
    };
  }, []);

  const selectedDevice = useMemo(
    () => devices.find((d) => d.ref.id === selectedId) ?? null,
    [devices, selectedId],
  );

  const activeZone = selectedDevice?.ref.zone ?? devices[0]?.ref.zone ?? 'ZONE_A';

  const handleSend = useCallback(
    async (deviceId: string, cmd: CommandRequest) => {
      setBusy(true);
      try {
        const res = await sendCommand(deviceId, cmd);
        showToast('ok', `Đã gửi ${cmd.type} tới ${deviceId} (id=${res.commandId})`);
      } catch (err) {
        const msg = err instanceof APIError ? err.message : String(err);
        showToast('err', `Lỗi gửi lệnh: ${msg}`);
      } finally {
        setBusy(false);
      }
    },
    [showToast],
  );

  const handleZoneEStop = async () => {
    setBusy(true);
    try {
      await triggerZoneEStop(activeZone, 'operator_console');
      showToast('err', `ĐÃ KÍCH HOẠT ZONE E-STOP cho ${activeZone}!`);
    } catch (err) {
      showToast('err', `Lỗi E-Stop: ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      setBusy(false);
    }
  };

  const handleResumeAll = async () => {
    const targets = devices.filter((d) => d.ref.zone === activeZone && d.online);
    if (targets.length === 0) return;
    setBusy(true);
    try {
      await Promise.all(targets.map((d) => sendCommand(d.ref.id, { type: 'RESUME' })));
      showToast('ok', `Đã gửi RESUME tới ${targets.length} thiết bị trong ${activeZone}`);
    } catch (err) {
      showToast('err', `Lỗi RESUME: ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="app-shell">
      <header className="topbar">
        <div className="brand">
          <span className="brand-dot" />
          <strong>SMART FACTORY</strong>
          <span className="brand-sub">OPS CONSOLE 2D (PixiJS)</span>
          <span className={`pill ${apiOnline ? 'pill-on' : 'pill-off'}`}>
            {apiOnline ? 'CORE API ONLINE' : 'MẤT KẾT NỐI API'}
          </span>
        </div>

        <div className="topbar-actions">
          {toast && <span className={`toast toast-${toast.kind}`}>{toast.text}</span>}
          <button type="button" className="btn btn-ok" disabled={busy} onClick={() => void handleResumeAll()}>
            RESUME ALL ({activeZone})
          </button>
          <button type="button" className="btn btn-estop" disabled={busy} onClick={() => void handleZoneEStop()}>
            ZONE E-STOP · {activeZone}
          </button>
        </div>
      </header>

      <main className="workspace">
        <DeviceList devices={devices} selectedId={selectedId} onSelect={setSelectedId} />
        <FactoryStage
          devices={devices}
          selectedId={selectedId}
          moveTarget={selectedDevice?.ref.class === 'asrs' ? null : pickedPoint}
          onSelectDevice={setSelectedId}
          onPickFloorPoint={setPickedPoint}
        />
        <div className="right-col">
          <ControlPanel device={selectedDevice} pickedPoint={pickedPoint} busy={busy} onSend={handleSend} />
          <EventFeed events={events} />
        </div>
      </main>
    </div>
  );
}
