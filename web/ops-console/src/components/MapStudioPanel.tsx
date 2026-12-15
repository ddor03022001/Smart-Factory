import { useRef, useState } from 'react';
import type { AffineFrame, FactoryMap, MapSummary, NodeKind } from '../types/spatial';
import type { StudioTool } from '../canvas/FactoryStage';

interface Props {
  map: FactoryMap | null;
  versions: MapSummary[];
  dirty: boolean;
  busy: boolean;
  tool: StudioTool;
  nodeKind: NodeKind;
  edgeBidirectional: boolean;
  onToolChange: (t: StudioTool) => void;
  onNodeKindChange: (k: NodeKind) => void;
  onEdgeBiChange: (bi: boolean) => void;
  onGenerate: () => Promise<void>;
  onNewDraftFromCurrent: () => Promise<void>;
  onSaveDraft: () => Promise<void>;
  onPublish: (id: string) => Promise<void>;
  onRollback: (id: string) => Promise<void>;
  onSelectVersion: (id: string) => Promise<void>;
  onUpdateFrame: (frameId: string, patch: Partial<AffineFrame>) => void;
  onImportFile: (rawJson: string) => Promise<void>;
}

export function MapStudioPanel({
  map,
  versions,
  dirty,
  busy,
  tool,
  nodeKind,
  edgeBidirectional,
  onToolChange,
  onNodeKindChange,
  onEdgeBiChange,
  onGenerate,
  onNewDraftFromCurrent,
  onSaveDraft,
  onPublish,
  onRollback,
  onSelectVersion,
  onUpdateFrame,
  onImportFile,
}: Props) {
  const fileRef = useRef<HTMLInputElement | null>(null);
  const [selectedFrameId, setSelectedFrameId] = useState<string>('asrs');

  const isDraft = map?.status === 'DRAFT';
  const activeFrame =
    map?.frames.find((f) => f.id === selectedFrameId) ?? map?.frames[0] ?? null;

  const handleFile = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const f = e.target.files?.[0];
    if (!f) return;
    const text = await f.text();
    e.target.value = '';
    await onImportFile(text);
  };

  return (
    <section className="panel studio-panel">
      <div className="panel-title">
        <span>Map Studio 2D</span>
        {map && (
          <span className={`badge ${map.status === 'PUBLISHED' ? 'badge-idle' : map.status === 'DRAFT' ? 'badge-busy' : 'badge-offline'}`}>
            v{map.version} · {map.status}
          </span>
        )}
      </div>

      <div className="studio-scroll">
        {/* Quick actions */}
        <div className="control-group">
          <div className="btn-row">
            <button type="button" className="btn btn-primary" disabled={busy} onClick={() => void onGenerate()}>
              Sinh bản đồ mẫu
            </button>
            <button type="button" className="btn btn-ghost" disabled={busy} onClick={() => fileRef.current?.click()}>
              Import .map JSON
            </button>
            <input ref={fileRef} type="file" accept=".json,.map" hidden onChange={(e) => void handleFile(e)} />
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
              <button type="button" className="btn btn-primary" disabled={busy || !dirty} onClick={() => void onSaveDraft()}>
                {dirty ? 'Lưu Draft *' : 'Đã lưu'}
              </button>
              <button type="button" className="btn btn-ok" disabled={busy} onClick={() => void onPublish(map.id)}>
                Publish v{map.version}
              </button>
            </div>
          )}
        </div>

        {/* Drawing tools (active when editing a DRAFT) */}
        {map && isDraft && (
          <>
            <div className="divider" />
            <div className="control-group">
              <div className="section-label">Công cụ vẽ trên bản đồ (Draft)</div>
              <div className="tool-grid">
                {(
                  [
                    ['select', 'Chọn'],
                    ['add_node', '+ Node'],
                    ['add_edge', '+ Edge'],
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
              {tool === 'add_node' && (
                <label className="field">
                  <span>Loại Node</span>
                  <select value={nodeKind} onChange={(e) => onNodeKindChange(e.target.value as NodeKind)}>
                    <option value="TRAVEL">TRAVEL (Điểm đi)</option>
                    <option value="RACK_SLOT">RACK_SLOT (Ô kệ)</option>
                    <option value="HANDOVER">HANDOVER (Cổng giao nhận)</option>
                    <option value="CHARGER">CHARGER (Trạm sạc)</option>
                    <option value="ELEVATOR">ELEVATOR (Thang nâng)</option>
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

        {/* Affine Frame Editor */}
        {map && map.frames.length > 0 && activeFrame && (
          <>
            <div className="divider" />
            <div className="control-group">
              <div className="section-label">Hệ tọa độ Affine đa hãng (Local → World)</div>
              <select
                className="select-full"
                value={activeFrame.id}
                onChange={(e) => setSelectedFrameId(e.target.value)}
              >
                {map.frames.map((f) => (
                  <option key={f.id} value={f.id}>
                    Frame: {f.id} ({f.deviceClass})
                  </option>
                ))}
              </select>
              <div className="field-grid">
                <label className="field">
                  <span>Tịnh tiến X (mm)</span>
                  <input
                    type="number"
                    step={100}
                    disabled={!isDraft}
                    value={activeFrame.txMm}
                    onChange={(e) => onUpdateFrame(activeFrame.id, { txMm: Number(e.target.value) })}
                  />
                </label>
                <label className="field">
                  <span>Tịnh tiến Y (mm)</span>
                  <input
                    type="number"
                    step={100}
                    disabled={!isDraft}
                    value={activeFrame.tyMm}
                    onChange={(e) => onUpdateFrame(activeFrame.id, { tyMm: Number(e.target.value) })}
                  />
                </label>
                <label className="field">
                  <span>Góc xoay (độ)</span>
                  <input
                    type="number"
                    step={90}
                    disabled={!isDraft}
                    value={activeFrame.rotDeg}
                    onChange={(e) => onUpdateFrame(activeFrame.id, { rotDeg: Number(e.target.value) })}
                  />
                </label>
                <label className="field">
                  <span>Scale X / Y</span>
                  <input
                    type="number"
                    step={1}
                    disabled={!isDraft}
                    value={activeFrame.scaleX}
                    onChange={(e) => onUpdateFrame(activeFrame.id, { scaleX: Number(e.target.value) || 1 })}
                  />
                </label>
              </div>
            </div>
          </>
        )}

        {/* Version History (PostgreSQL map_db) */}
        <div className="divider" />
        <div className="control-group">
          <div className="section-label">Phiên bản bản đồ ({versions.length})</div>
          {versions.length === 0 ? (
            <div className="empty">Chưa có bản đồ nào trong PostgreSQL.</div>
          ) : (
            <div className="version-list">
              {versions.map((v) => (
                <div key={v.id} className={`version-item${map?.id === v.id ? ' selected' : ''}`}>
                  <button type="button" className="version-main" onClick={() => void onSelectVersion(v.id)}>
                    <strong>v{v.version} · {v.status}</strong>
                    <span>{v.nodeCount}N / {v.edgeCount}E / {v.zoneCount}Z</span>
                  </button>
                  {v.status === 'ARCHIVED' && (
                    <button type="button" className="btn btn-warn btn-xs" disabled={busy} onClick={() => void onRollback(v.id)}>
                      Rollback
                    </button>
                  )}
                  {v.status === 'DRAFT' && (
                    <button type="button" className="btn btn-ok btn-xs" disabled={busy} onClick={() => void onPublish(v.id)}>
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
