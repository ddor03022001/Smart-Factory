import { useState } from 'react';
import type {
  LocationKind,
  Matrix2D,
  SiteMap,
  WarehouseMap,
  WarehouseMapSummary,
} from '../types/spatial';
import type { StudioTool } from '../canvas/FactoryStage';

interface Props {
  siteMap: SiteMap | null;
  warehouseId: string;
  map: WarehouseMap | null;
  activeFloorId: string;
  activeDirectLayerId: string;
  versions: WarehouseMapSummary[];
  dirty: boolean;
  busy: boolean;
  tool: StudioTool;
  locationKind: LocationKind;
  edgeBidirectional: boolean;
  onSelectWarehouse: (whId: string) => void;
  onSelectDirectLayer: (layerId: string) => void;
  onToggleLayer: (layerId: string, enabled: boolean) => void;
  onToolChange: (t: StudioTool) => void;
  onLocationKindChange: (k: LocationKind) => void;
  onEdgeBiChange: (bi: boolean) => void;
  onGenerate: () => Promise<void>;
  onNewDraftFromCurrent: () => Promise<void>;
  onSaveDraft: () => Promise<void>;
  onPublish: (id: string) => Promise<void>;
  onSelectVersion: (id: string) => Promise<void>;
  onUpdateFrameMatrix: (layerId: string, floorId: string, patch: Partial<Matrix2D>, tzMm?: number) => void;
}

export function MapStudioPanel({
  siteMap,
  warehouseId,
  map,
  activeFloorId,
  activeDirectLayerId,
  versions,
  dirty,
  busy,
  tool,
  locationKind,
  edgeBidirectional,
  onSelectWarehouse,
  onSelectDirectLayer,
  onToggleLayer,
  onToolChange,
  onLocationKindChange,
  onEdgeBiChange,
  onGenerate,
  onNewDraftFromCurrent,
  onSaveDraft,
  onPublish,
  onSelectVersion,
  onUpdateFrameMatrix,
}: Props) {
  const [selectedLayerId, setSelectedLayerId] = useState<string>('');

  const isDraft = map?.status === 'DRAFT';
  const directLayers = map?.layers.filter((l) => l.controlMode === 'DIRECT') ?? [];
  const frameLayer =
    map?.layers.find((l) => l.id === selectedLayerId) ?? map?.layers[0] ?? null;
  const activeFrame =
    frameLayer?.frames.find((f) => f.floorId === activeFloorId && !f.deviceId) ??
    frameLayer?.frames.find((f) => f.floorId === activeFloorId) ??
    null;

  return (
    <section className="panel studio-panel">
      <div className="panel-title">
        <span>Map Studio 3 Tầng</span>
        {map && (
          <span
            className={`badge ${map.status === 'PUBLISHED' ? 'badge-idle' : map.status === 'DRAFT' ? 'badge-busy' : 'badge-offline'}`}
          >
            v{map.version} · {map.status}
          </span>
        )}
      </div>

      <div className="studio-scroll">
        {/* Tier 1: Warehouse selector */}
        <div className="control-group">
          <div className="section-label">Tầng 1 · Kho ({siteMap?.siteId ?? 'SITE01'})</div>
          {siteMap && siteMap.warehouses.length > 0 ? (
            <select
              className="select-full"
              value={warehouseId}
              onChange={(e) => onSelectWarehouse(e.target.value)}
            >
              {siteMap.warehouses.map((w) => (
                <option key={w.warehouseId} value={w.warehouseId}>
                  {w.warehouseId} · {w.name} ({w.rotDeg}°)
                </option>
              ))}
            </select>
          ) : (
            <div className="empty">Kho hiện tại: {warehouseId}</div>
          )}

          <div className="btn-row">
            <button type="button" className="btn btn-primary" disabled={busy} onClick={() => void onGenerate()}>
              Sinh bản đồ mẫu 3 tầng
            </button>
          </div>

          {map && !isDraft && (
            <button
              type="button"
              className="btn btn-accent"
              disabled={busy}
              onClick={() => void onNewDraftFromCurrent()}
            >
              Tạo bản nháp (Draft) từ v{map.version} để sửa
            </button>
          )}

          {map && isDraft && (
            <div className="btn-row">
              <button
                type="button"
                className="btn btn-primary"
                disabled={busy || !dirty}
                onClick={() => void onSaveDraft()}
              >
                {dirty ? 'Lưu Draft *' : 'Đã lưu'}
              </button>
              <button type="button" className="btn btn-ok" disabled={busy} onClick={() => void onPublish(map.id)}>
                Publish v{map.version}
              </button>
            </div>
          )}
        </div>

        {/* Tier 3: Toggleable Device Layers */}
        {map && map.layers.length > 0 && (
          <>
            <div className="divider" />
            <div className="control-group">
              <div className="section-label">Tầng 3 · Lớp thiết bị ({map.layers.length})</div>
              {map.layers.map((ly) => (
                <label key={ly.id} className="check-row">
                  <input
                    type="checkbox"
                    checked={ly.enabled}
                    onChange={(e) => onToggleLayer(ly.id, e.target.checked)}
                  />
                  <span>
                    <strong>{ly.name ?? ly.id}</strong> · {ly.controlMode} ({ly.bindings.length} bind
                    {ly.graph ? ` / ${ly.graph.nodes.length}N` : ''})
                  </span>
                </label>
              ))}
            </div>
          </>
        )}

        {/* Drawing tools (active when editing a DRAFT) */}
        {map && isDraft && (
          <>
            <div className="divider" />
            <div className="control-group">
              <div className="section-label">Công cụ vẽ trên Draft (Tầng {activeFloorId})</div>
              <div className="tool-grid">
                {(
                  [
                    ['select', 'Chọn'],
                    ['add_location', '+ Vị trí T2'],
                    ['add_node', '+ Node T3'],
                    ['add_edge', '+ Edge T3'],
                    ['add_zone', '+ SafeArea'],
                  ] as const
                ).map(([t, label]) => (
                  <button
                    key={t}
                    type="button"
                    className={`btn ${tool === t ? 'btn-primary' : 'btn-ghost'}`}
                    onClick={() => onToolChange(t)}
                  >
                    {label}
                  </button>
                ))}
              </div>
              {tool === 'add_location' && (
                <label className="field">
                  <span>Loại vị trí chung (Tầng 2)</span>
                  <select
                    value={locationKind}
                    onChange={(e) => onLocationKindChange(e.target.value as LocationKind)}
                  >
                    <option value="RACK_SLOT">RACK_SLOT (Ô kệ)</option>
                    <option value="HANDOVER">HANDOVER (Cổng giao nhận)</option>
                    <option value="WORKSTATION">WORKSTATION (Trạm thao tác)</option>
                    <option value="CHARGER">CHARGER (Trạm sạc)</option>
                    <option value="ELEVATOR_DOOR">ELEVATOR_DOOR (Cửa thang nâng)</option>
                    <option value="DOOR">DOOR (Cửa xưởng)</option>
                    <option value="BUFFER">BUFFER (Vùng đệm)</option>
                  </select>
                </label>
              )}
              {(tool === 'add_node' || tool === 'add_edge') && directLayers.length > 0 && (
                <label className="field">
                  <span>Lớp DIRECT đang sửa</span>
                  <select
                    value={activeDirectLayerId}
                    onChange={(e) => onSelectDirectLayer(e.target.value)}
                  >
                    {directLayers.map((l) => (
                      <option key={l.id} value={l.id}>
                        {l.name ?? l.id}
                      </option>
                    ))}
                  </select>
                </label>
              )}
              {tool === 'add_edge' && (
                <label className="check-row">
                  <input
                    type="checkbox"
                    checked={edgeBidirectional}
                    onChange={(e) => onEdgeBiChange(e.target.checked)}
                  />
                  <span>Đường 2 chiều (Bidirectional)</span>
                </label>
              )}
            </div>
          </>
        )}

        {/* Per-Floor 6-DOF Affine Frame Editor */}
        {map && map.layers.length > 0 && frameLayer && (
          <>
            <div className="divider" />
            <div className="control-group">
              <div className="section-label">Affine 6-DOF theo tầng ({activeFloorId})</div>
              <select
                className="select-full"
                value={frameLayer.id}
                onChange={(e) => setSelectedLayerId(e.target.value)}
              >
                {map.layers.map((l) => (
                  <option key={l.id} value={l.id}>
                    {l.name ?? l.id} ({l.deviceClass})
                  </option>
                ))}
              </select>
              {activeFrame ? (
                <div className="field-grid">
                  <label className="field">
                    <span>TX (mm)</span>
                    <input
                      type="number"
                      step={100}
                      disabled={!isDraft}
                      value={activeFrame.matrix.tx}
                      onChange={(e) =>
                        onUpdateFrameMatrix(frameLayer.id, activeFloorId, { tx: Number(e.target.value) })
                      }
                    />
                  </label>
                  <label className="field">
                    <span>TY (mm)</span>
                    <input
                      type="number"
                      step={100}
                      disabled={!isDraft}
                      value={activeFrame.matrix.ty}
                      onChange={(e) =>
                        onUpdateFrameMatrix(frameLayer.id, activeFloorId, { ty: Number(e.target.value) })
                      }
                    />
                  </label>
                  <label className="field">
                    <span>TZ (mm)</span>
                    <input
                      type="number"
                      step={100}
                      disabled={!isDraft}
                      value={activeFrame.tzMm ?? 0}
                      onChange={(e) =>
                        onUpdateFrameMatrix(frameLayer.id, activeFloorId, {}, Number(e.target.value))
                      }
                    />
                  </label>
                  <label className="field">
                    <span>Chế độ / Sai số</span>
                    <input
                      type="text"
                      disabled
                      value={`${activeFrame.calibrationMode} (${(activeFrame.maxErrorMm ?? 0).toFixed(1)}mm)`}
                    />
                  </label>
                </div>
              ) : (
                <div className="empty">Lớp này chưa có khung Affine cho tầng {activeFloorId}.</div>
              )}
            </div>
          </>
        )}

        {/* Version History (PostgreSQL map_db.warehouse_maps) */}
        <div className="divider" />
        <div className="control-group">
          <div className="section-label">Phiên bản bản đồ kho ({versions.length})</div>
          {versions.length === 0 ? (
            <div className="empty">Chưa có bản đồ kho nào trong PostgreSQL.</div>
          ) : (
            <div className="version-list">
              {versions.map((v) => (
                <div key={v.id} className={`version-item${map?.id === v.id ? ' selected' : ''}`}>
                  <button type="button" className="version-main" onClick={() => void onSelectVersion(v.id)}>
                    <strong>
                      v{v.version} · {v.status}
                    </strong>
                    <span>
                      {v.locationCount} Loc / {v.layerCount} Layer / {v.zoneCount} Zone
                    </span>
                  </button>
                  {v.status === 'DRAFT' && (
                    <button
                      type="button"
                      className="btn btn-ok btn-xs"
                      disabled={busy}
                      onClick={() => void onPublish(v.id)}
                    >
                      Publish
                    </button>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
      </div>
    </section>
  );
}
