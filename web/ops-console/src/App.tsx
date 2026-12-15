import { useCallback, useEffect, useMemo, useState } from 'react';
import { APIError, fetchDevices, fetchEvents, sendCommand, triggerZoneEStop } from './api/client';
import {
  createDraftMap,
  fetchActiveMap,
  fetchMapById,
  generateMap,
  importMapJSON,
  listMaps,
  publishMap,
  rollbackMap,
  updateDraftMap,
} from './api/spatial';
import { FactoryStage, type StudioTool } from './canvas/FactoryStage';
import type { Point2D } from './canvas/viewport';
import { ControlPanel } from './components/ControlPanel';
import { DeviceList } from './components/DeviceList';
import { EventFeed } from './components/EventFeed';
import { MapStudioPanel } from './components/MapStudioPanel';
import type { CommandRequest, Device, PlatformEvent } from './types/canonical';
import type { AffineFrame, FactoryMap, MapNode, MapSummary, NodeKind } from './types/spatial';

export function App() {
  const [devices, setDevices] = useState<Device[]>([]);
  const [events, setEvents] = useState<PlatformEvent[]>([]);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [pickedPoint, setPickedPoint] = useState<Point2D | null>(null);
  const [apiOnline, setApiOnline] = useState(false);
  const [busy, setBusy] = useState(false);
  const [toast, setToast] = useState<{ kind: 'ok' | 'err'; text: string } | null>(null);

  // Step 3: Spatial Engine & Map Studio state
  const [mode, setMode] = useState<'ops' | 'studio'>('ops');
  const [currentMap, setCurrentMap] = useState<FactoryMap | null>(null);
  const [mapVersions, setMapVersions] = useState<MapSummary[]>([]);
  const [activeSubMapId, setActiveSubMapId] = useState<string>('F1');
  const [mapDirty, setMapDirty] = useState(false);
  const [studioTool, setStudioTool] = useState<StudioTool>('select');
  const [nodeKind, setNodeKind] = useState<NodeKind>('TRAVEL');
  const [edgeBi, setEdgeBi] = useState(true);
  const [edgeFromId, setEdgeFromId] = useState<string | null>(null);
  const [zoneCornerA, setZoneCornerA] = useState<Point2D | null>(null);

  const showToast = useCallback((kind: 'ok' | 'err', text: string) => {
    setToast({ kind, text });
  }, []);

  const loadMaps = useCallback(async (selectId?: string) => {
    try {
      const [active, versions] = await Promise.all([fetchActiveMap(), listMaps()]);
      setMapVersions(versions);
      let loaded = active;
      if (selectId) {
        loaded = await fetchMapById(selectId);
      } else if (!loaded && versions.length > 0) {
        loaded = await fetchMapById(versions[0].id);
      }
      if (loaded) {
        setCurrentMap(loaded);
        setMapDirty(false);
        setActiveSubMapId((prev) =>
          loaded.subMaps.some((s) => s.id === prev) ? prev : loaded.subMaps[0]?.id ?? 'F1',
        );
      }
    } catch {
      // Spatial engine may not be started yet; UI stays functional in Ops mode.
    }
  }, []);

  useEffect(() => {
    void loadMaps();
  }, [loadMaps]);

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
        showToast('err', `Lỗi gửi lệnh: ${err instanceof APIError ? err.message : String(err)}`);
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

  // --- Map Studio handlers ---
  const handleGenerateMap = async () => {
    setBusy(true);
    try {
      const m = await generateMap({ safetyZoneName: activeZone, publish: true });
      await loadMaps(m.id);
      showToast('ok', `Đã sinh & publish bản đồ v${m.version} (${m.nodes.length} node, ${m.edges.length} cạnh)`);
    } catch (err) {
      showToast('err', `Lỗi sinh bản đồ: ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      setBusy(false);
    }
  };

  const handleNewDraftFromCurrent = async () => {
    if (!currentMap) return;
    setBusy(true);
    try {
      const draft = await createDraftMap({
        site: currentMap.site,
        name: currentMap.name,
        subMaps: currentMap.subMaps,
        nodes: currentMap.nodes,
        edges: currentMap.edges,
        zones: currentMap.zones,
        frames: currentMap.frames,
      });
      await loadMaps(draft.id);
      showToast('ok', `Đã tạo Draft v${draft.version} để chỉnh sửa`);
    } catch (err) {
      showToast('err', `Lỗi tạo draft: ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      setBusy(false);
    }
  };

  const handleSaveDraft = async () => {
    if (!currentMap || currentMap.status !== 'DRAFT') return;
    setBusy(true);
    try {
      const saved = await updateDraftMap(currentMap.id, currentMap);
      setCurrentMap(saved);
      setMapDirty(false);
      await loadMaps(saved.id);
      showToast('ok', `Đã lưu Draft v${saved.version} vào PostgreSQL`);
    } catch (err) {
      showToast('err', `Lỗi lưu draft: ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      setBusy(false);
    }
  };

  const handlePublish = async (id: string) => {
    setBusy(true);
    try {
      if (currentMap && currentMap.id === id && currentMap.status === 'DRAFT' && mapDirty) {
        await updateDraftMap(id, currentMap);
      }
      const pub = await publishMap(id);
      await loadMaps(pub.id);
      setStudioTool('select');
      showToast('ok', `Đã Publish bản đồ v${pub.version}`);
    } catch (err) {
      showToast('err', `Lỗi publish: ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      setBusy(false);
    }
  };

  const handleRollback = async (id: string) => {
    setBusy(true);
    try {
      const pub = await rollbackMap(id);
      await loadMaps(pub.id);
      showToast('ok', `Đã Rollback về bản đồ v${pub.version}`);
    } catch (err) {
      showToast('err', `Lỗi rollback: ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      setBusy(false);
    }
  };

  const handleImportFile = async (rawJson: string) => {
    setBusy(true);
    try {
      const draft = await importMapJSON(rawJson);
      await loadMaps(draft.id);
      showToast('ok', `Đã import Draft v${draft.version} (${draft.nodes.length} node)`);
    } catch (err) {
      showToast('err', `Lỗi import: ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      setBusy(false);
    }
  };

  const handleStudioClickFloor = useCallback(
    (pt: Point2D) => {
      if (!currentMap || currentMap.status !== 'DRAFT') return;
      if (studioTool === 'add_node') {
        const id = `${activeSubMapId}_U_${Date.now().toString(36).slice(-4).toUpperCase()}`;
        setCurrentMap({
          ...currentMap,
          nodes: [...currentMap.nodes, { id, subMapId: activeSubMapId, kind: nodeKind, xMm: pt.x, yMm: pt.y }],
        });
        setMapDirty(true);
        showToast('ok', `Thêm node ${id} (${nodeKind}) tại (${pt.x}, ${pt.y})`);
      } else if (studioTool === 'add_zone') {
        if (!zoneCornerA) {
          setZoneCornerA(pt);
        } else {
          const minX = Math.min(zoneCornerA.x, pt.x);
          const maxX = Math.max(zoneCornerA.x, pt.x);
          const minY = Math.min(zoneCornerA.y, pt.y);
          const maxY = Math.max(zoneCornerA.y, pt.y);
          if (maxX - minX < 200 || maxY - minY < 200) {
            setZoneCornerA(null);
            return;
          }
          const zid = `SAFE_${Date.now().toString(36).slice(-4).toUpperCase()}`;
          setCurrentMap({
            ...currentMap,
            zones: [
              ...currentMap.zones,
              {
                id: zid,
                subMapId: activeSubMapId,
                name: `SafeArea ${zid}`,
                kind: 'SAFE_AREA',
                safetyZone: activeZone,
                polygon: [
                  { x: minX, y: minY },
                  { x: maxX, y: minY },
                  { x: maxX, y: maxY },
                  { x: minX, y: maxY },
                ],
              },
            ],
          });
          setZoneCornerA(null);
          setMapDirty(true);
          showToast('ok', `Đã thêm vùng ${zid}`);
        }
      }
    },
    [currentMap, studioTool, activeSubMapId, nodeKind, zoneCornerA, activeZone, showToast],
  );

  const handleStudioClickNode = useCallback(
    (node: MapNode) => {
      if (!currentMap || currentMap.status !== 'DRAFT' || studioTool !== 'add_edge') return;
      if (!edgeFromId) {
        setEdgeFromId(node.id);
        return;
      }
      if (edgeFromId === node.id) {
        setEdgeFromId(null);
        return;
      }
      const from = currentMap.nodes.find((n) => n.id === edgeFromId);
      const len = from ? Math.hypot(node.xMm - from.xMm, node.yMm - from.yMm) : 0;
      const eid = `E_${edgeFromId}_${node.id}_${Date.now().toString(36).slice(-3)}`;
      setCurrentMap({
        ...currentMap,
        edges: [
          ...currentMap.edges,
          { id: eid, subMapId: activeSubMapId, from: edgeFromId, to: node.id, bidirectional: edgeBi, lengthMm: len },
        ],
      });
      setEdgeFromId(null);
      setMapDirty(true);
      showToast('ok', `Nối cạnh ${edgeFromId} ${edgeBi ? '↔' : '→'} ${node.id}`);
    },
    [currentMap, studioTool, edgeFromId, activeSubMapId, edgeBi, showToast],
  );

  const handleUpdateFrame = (frameId: string, patch: Partial<AffineFrame>) => {
    if (!currentMap || currentMap.status !== 'DRAFT') return;
    setCurrentMap({
      ...currentMap,
      frames: currentMap.frames.map((f) => (f.id === frameId ? { ...f, ...patch } : f)),
    });
    setMapDirty(true);
  };

  return (
    <div className="app-shell">
      <header className="topbar">
        <div className="brand">
          <span className="brand-dot" />
          <strong>SMART FACTORY</strong>
          <div className="mode-tabs">
            <button
              type="button"
              className={`tab-btn${mode === 'ops' ? ' active' : ''}`}
              onClick={() => {
                setMode('ops');
                setStudioTool('select');
              }}
            >
              Vận hành (Ops)
            </button>
            <button
              type="button"
              className={`tab-btn${mode === 'studio' ? ' active' : ''}`}
              onClick={() => setMode('studio')}
            >
              Map Studio 2D
            </button>
          </div>
          {currentMap && currentMap.subMaps.length > 0 && (
            <select
              className="floor-select"
              value={activeSubMapId}
              onChange={(e) => setActiveSubMapId(e.target.value)}
            >
              {currentMap.subMaps.map((sm) => (
                <option key={sm.id} value={sm.id}>
                  {sm.name} ({sm.id})
                </option>
              ))}
            </select>
          )}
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
          map={currentMap}
          activeSubMapId={activeSubMapId}
          studioMode={mode === 'studio'}
          studioTool={studioTool}
          edgeFromNodeId={edgeFromId}
          zoneCornerA={zoneCornerA}
          onSelectDevice={setSelectedId}
          onPickFloorPoint={setPickedPoint}
          onStudioClickFloor={handleStudioClickFloor}
          onStudioClickNode={handleStudioClickNode}
        />
        <div className="right-col">
          {mode === 'studio' ? (
            <MapStudioPanel
              map={currentMap}
              versions={mapVersions}
              dirty={mapDirty}
              busy={busy}
              tool={studioTool}
              nodeKind={nodeKind}
              edgeBidirectional={edgeBi}
              onToolChange={(t) => {
                setStudioTool(t);
                setEdgeFromId(null);
                setZoneCornerA(null);
              }}
              onNodeKindChange={setNodeKind}
              onEdgeBiChange={setEdgeBi}
              onGenerate={handleGenerateMap}
              onNewDraftFromCurrent={handleNewDraftFromCurrent}
              onSaveDraft={handleSaveDraft}
              onPublish={handlePublish}
              onRollback={handleRollback}
              onSelectVersion={(id) => loadMaps(id)}
              onUpdateFrame={handleUpdateFrame}
              onImportFile={handleImportFile}
            />
          ) : (
            <>
              <ControlPanel device={selectedDevice} pickedPoint={pickedPoint} busy={busy} onSend={handleSend} />
              <EventFeed events={events} />
            </>
          )}
        </div>
      </main>
    </div>
  );
}
