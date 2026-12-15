import { useCallback, useEffect, useMemo, useState } from 'react';
import { APIError, fetchDevices, fetchEvents, sendCommand, triggerZoneEStop } from './api/client';
import {
  createWarehouseDraft,
  fetchActiveSiteMap,
  fetchActiveWarehouseMap,
  fetchWarehouseMapById,
  generateWarehouseMap,
  listWarehouseMaps,
  publishWarehouseMap,
  updateWarehouseDraft,
} from './api/spatial';
import { FactoryStage, type StudioTool } from './canvas/FactoryStage';
import type { Point2D } from './canvas/viewport';
import { ControlPanel } from './components/ControlPanel';
import { DeviceList } from './components/DeviceList';
import { EventFeed } from './components/EventFeed';
import { MapStudioPanel } from './components/MapStudioPanel';
import type { CommandRequest, Device, PlatformEvent } from './types/canonical';
import type {
  GraphNode,
  LocationKind,
  Matrix2D,
  SiteMap,
  WarehouseMap,
  WarehouseMapSummary,
} from './types/spatial';

const DEFAULT_SITE = 'SITE01';
const DEFAULT_WAREHOUSE = 'WH_MAIN_01';

export function App() {
  const [devices, setDevices] = useState<Device[]>([]);
  const [events, setEvents] = useState<PlatformEvent[]>([]);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [pickedPoint, setPickedPoint] = useState<Point2D | null>(null);
  const [apiOnline, setApiOnline] = useState(false);
  const [busy, setBusy] = useState(false);
  const [toast, setToast] = useState<{ kind: 'ok' | 'err'; text: string } | null>(null);

  // 3-tier Spatial Engine & Map Studio state
  const [mode, setMode] = useState<'ops' | 'studio'>('ops');
  const [siteMap, setSiteMap] = useState<SiteMap | null>(null);
  const [warehouseId, setWarehouseId] = useState<string>(DEFAULT_WAREHOUSE);
  const [currentMap, setCurrentMap] = useState<WarehouseMap | null>(null);
  const [mapVersions, setMapVersions] = useState<WarehouseMapSummary[]>([]);
  const [activeFloorId, setActiveFloorId] = useState<string>('F1');
  const [activeDirectLayerId, setActiveDirectLayerId] = useState<string>('');
  const [mapDirty, setMapDirty] = useState(false);
  const [studioTool, setStudioTool] = useState<StudioTool>('select');
  const [locationKind, setLocationKind] = useState<LocationKind>('RACK_SLOT');
  const [edgeBi, setEdgeBi] = useState(true);
  const [edgeFromId, setEdgeFromId] = useState<string | null>(null);
  const [zoneCornerA, setZoneCornerA] = useState<Point2D | null>(null);

  const showToast = useCallback((kind: 'ok' | 'err', text: string) => {
    setToast({ kind, text });
  }, []);

  const loadWarehouseMaps = useCallback(async (whId: string, selectId?: string) => {
    try {
      const [active, versions] = await Promise.all([
        fetchActiveWarehouseMap(whId),
        listWarehouseMaps(whId),
      ]);
      setMapVersions(versions);
      let loaded = active;
      if (selectId) {
        loaded = await fetchWarehouseMapById(whId, selectId);
      } else if (!loaded && versions.length > 0) {
        loaded = await fetchWarehouseMapById(whId, versions[0].id);
      }
      if (loaded) {
        setCurrentMap(loaded);
        setMapDirty(false);
        setActiveFloorId((prev) =>
          loaded.floors.some((f) => f.id === prev) ? prev : loaded.floors[0]?.id ?? 'F1',
        );
        const firstDirect = loaded.layers.find((l) => l.controlMode === 'DIRECT')?.id ?? '';
        setActiveDirectLayerId((prev) =>
          loaded.layers.some((l) => l.id === prev && l.controlMode === 'DIRECT')
            ? prev
            : firstDirect,
        );
      } else {
        setCurrentMap(null);
      }
    } catch {
      // Spatial engine may not be started yet; UI stays functional in Ops mode.
    }
  }, []);

  useEffect(() => {
    let alive = true;
    void (async () => {
      try {
        const sm = await fetchActiveSiteMap(DEFAULT_SITE);
        if (!alive) return;
        setSiteMap(sm);
        const initialWH = sm?.warehouses[0]?.warehouseId ?? DEFAULT_WAREHOUSE;
        setWarehouseId(initialWH);
        await loadWarehouseMaps(initialWH);
      } catch {
        if (alive) await loadWarehouseMaps(DEFAULT_WAREHOUSE);
      }
    })();
    return () => {
      alive = false;
    };
  }, [loadWarehouseMaps]);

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

  // --- Map Studio 3-tier handlers ---
  const handleSelectWarehouse = (nextWH: string) => {
    setWarehouseId(nextWH);
    setStudioTool('select');
    setEdgeFromId(null);
    setZoneCornerA(null);
    void loadWarehouseMaps(nextWH);
  };

  const handleGenerateMap = async () => {
    setBusy(true);
    try {
      const m = await generateWarehouseMap(warehouseId, { siteId: DEFAULT_SITE, publish: true });
      await loadWarehouseMaps(warehouseId, m.id);
      showToast(
        'ok',
        `Đã sinh & publish bản đồ kho ${m.warehouseId} v${m.version} (${m.locations.length} vị trí, ${m.layers.length} lớp)`,
      );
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
      const draft = await createWarehouseDraft(warehouseId, {
        name: currentMap.name,
        floors: currentMap.floors,
        locations: currentMap.locations,
        elevators: currentMap.elevators,
        zones: currentMap.zones,
        layers: currentMap.layers,
      });
      await loadWarehouseMaps(warehouseId, draft.id);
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
      const saved = await updateWarehouseDraft(warehouseId, currentMap.id, currentMap);
      setCurrentMap(saved);
      setMapDirty(false);
      await loadWarehouseMaps(warehouseId, saved.id);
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
        await updateWarehouseDraft(warehouseId, id, currentMap);
      }
      const res = await publishWarehouseMap(warehouseId, id);
      await loadWarehouseMaps(warehouseId, res.map.id);
      setStudioTool('select');
      showToast('ok', `Đã Publish v${res.map.version} — Lưu ý: chỉ publish khi kho đã dừng chạy`);
    } catch (err) {
      showToast('err', `Lỗi publish: ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      setBusy(false);
    }
  };

  const handleToggleLayer = (layerId: string, enabled: boolean) => {
    if (!currentMap) return;
    setCurrentMap({
      ...currentMap,
      layers: currentMap.layers.map((l) => (l.id === layerId ? { ...l, enabled } : l)),
    });
    if (currentMap.status === 'DRAFT') {
      setMapDirty(true);
    }
  };

  const handleStudioClickFloor = useCallback(
    (pt: Point2D) => {
      if (!currentMap || currentMap.status !== 'DRAFT') return;
      const floor = currentMap.floors.find((f) => f.id === activeFloorId);
      const zMm = floor?.zMm ?? 0;

      if (studioTool === 'add_location') {
        const id = `LOC-${activeFloorId}-${Date.now().toString(36).slice(-4).toUpperCase()}`;
        setCurrentMap({
          ...currentMap,
          locations: [
            ...currentMap.locations,
            {
              id,
              floorId: activeFloorId,
              kind: locationKind,
              xMm: pt.x,
              yMm: pt.y,
              zMm,
              approachDegs: [0, 180],
              sizeMm: { lengthMm: 1200, widthMm: 1000, heightMm: 1400 },
              maxPayloadKg: 1500,
              enabled: true,
            },
          ],
        });
        setMapDirty(true);
        showToast('ok', `Thêm vị trí T2 ${id} (${locationKind}) tại (${pt.x}, ${pt.y})`);
      } else if (studioTool === 'add_node') {
        if (!activeDirectLayerId) {
          showToast('err', 'Chưa có lớp DIRECT để thêm GraphNode');
          return;
        }
        const nid = `${activeFloorId}_U_${Date.now().toString(36).slice(-4).toUpperCase()}`;
        setCurrentMap({
          ...currentMap,
          layers: currentMap.layers.map((ly) =>
            ly.id === activeDirectLayerId && ly.controlMode === 'DIRECT'
              ? {
                  ...ly,
                  graph: {
                    nodes: [
                      ...(ly.graph?.nodes ?? []),
                      { id: nid, floorId: activeFloorId, xMm: pt.x, yMm: pt.y },
                    ],
                    edges: ly.graph?.edges ?? [],
                  },
                }
              : ly,
          ),
        });
        setMapDirty(true);
        showToast('ok', `Thêm GraphNode ${nid} vào ${activeDirectLayerId}`);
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
                floorId: activeFloorId,
                name: `SafeArea ${zid}`,
                kind: 'SAFE_AREA',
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
    [currentMap, studioTool, activeFloorId, locationKind, activeDirectLayerId, zoneCornerA, showToast],
  );

  const handleStudioClickNode = useCallback(
    (node: GraphNode) => {
      if (!currentMap || currentMap.status !== 'DRAFT' || studioTool !== 'add_edge') return;
      if (!edgeFromId) {
        setEdgeFromId(node.id);
        return;
      }
      if (edgeFromId === node.id) {
        setEdgeFromId(null);
        return;
      }
      const layer = currentMap.layers.find((l) => l.id === activeDirectLayerId);
      const from = layer?.graph?.nodes.find((n) => n.id === edgeFromId);
      const len = from ? Math.hypot(node.xMm - from.xMm, node.yMm - from.yMm) : 0;
      const eid = `E_${edgeFromId}_${node.id}_${Date.now().toString(36).slice(-3)}`;
      setCurrentMap({
        ...currentMap,
        layers: currentMap.layers.map((ly) =>
          ly.id === activeDirectLayerId && ly.graph
            ? {
                ...ly,
                graph: {
                  ...ly.graph,
                  edges: [
                    ...ly.graph.edges,
                    {
                      id: eid,
                      floorId: activeFloorId,
                      from: edgeFromId,
                      to: node.id,
                      shape: 'LINE',
                      bidirectional: edgeBi,
                      lengthMm: len,
                    },
                  ],
                },
              }
            : ly,
        ),
      });
      setEdgeFromId(null);
      setMapDirty(true);
      showToast('ok', `Nối cạnh ${edgeFromId} ${edgeBi ? '↔' : '→'} ${node.id}`);
    },
    [currentMap, studioTool, edgeFromId, activeDirectLayerId, activeFloorId, edgeBi, showToast],
  );

  const handleUpdateFrameMatrix = (
    layerId: string,
    floorId: string,
    patch: Partial<Matrix2D>,
    tzMm?: number,
  ) => {
    if (!currentMap || currentMap.status !== 'DRAFT') return;
    setCurrentMap({
      ...currentMap,
      layers: currentMap.layers.map((ly) => {
        if (ly.id !== layerId) return ly;
        let updated = false;
        const nextFrames = ly.frames.map((fr) => {
          if (!updated && fr.floorId === floorId && !fr.deviceId) {
            updated = true;
            return {
              ...fr,
              matrix: { ...fr.matrix, ...patch },
              tzMm: tzMm !== undefined ? tzMm : fr.tzMm,
            };
          }
          return fr;
        });
        if (!updated) {
          return {
            ...ly,
            frames: ly.frames.map((fr) =>
              fr.floorId === floorId
                ? {
                    ...fr,
                    matrix: { ...fr.matrix, ...patch },
                    tzMm: tzMm !== undefined ? tzMm : fr.tzMm,
                  }
                : fr,
            ),
          };
        }
        return { ...ly, frames: nextFrames };
      }),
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
              Map Studio 3 Tầng
            </button>
          </div>
          {currentMap && currentMap.floors.length > 0 && (
            <select
              className="floor-select"
              value={activeFloorId}
              onChange={(e) => setActiveFloorId(e.target.value)}
            >
              {currentMap.floors.map((fl) => (
                <option key={fl.id} value={fl.id}>
                  {fl.name} ({fl.id})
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
          activeFloorId={activeFloorId}
          activeDirectLayerId={activeDirectLayerId}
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
              siteMap={siteMap}
              warehouseId={warehouseId}
              map={currentMap}
              activeFloorId={activeFloorId}
              activeDirectLayerId={activeDirectLayerId}
              versions={mapVersions}
              dirty={mapDirty}
              busy={busy}
              tool={studioTool}
              locationKind={locationKind}
              edgeBidirectional={edgeBi}
              onSelectWarehouse={handleSelectWarehouse}
              onSelectDirectLayer={setActiveDirectLayerId}
              onToggleLayer={handleToggleLayer}
              onToolChange={(t) => {
                setStudioTool(t);
                setEdgeFromId(null);
                setZoneCornerA(null);
              }}
              onLocationKindChange={setLocationKind}
              onEdgeBiChange={setEdgeBi}
              onGenerate={handleGenerateMap}
              onNewDraftFromCurrent={handleNewDraftFromCurrent}
              onSaveDraft={handleSaveDraft}
              onPublish={handlePublish}
              onSelectVersion={(id) => loadWarehouseMaps(warehouseId, id)}
              onUpdateFrameMatrix={handleUpdateFrameMatrix}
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
