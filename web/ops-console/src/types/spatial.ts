export type MapStatus = 'DRAFT' | 'PUBLISHED' | 'ARCHIVED';
export type NodeKind = 'TRAVEL' | 'RACK_SLOT' | 'HANDOVER' | 'CHARGER' | 'ELEVATOR';
export type ZoneKind = 'SAFE_AREA' | 'NO_GO' | 'SPEED_LIMIT';

export interface Point2D {
  x: number;
  y: number;
}

export interface Point3D {
  x: number;
  y: number;
  z: number;
}

export interface SubMap {
  id: string;
  name: string;
  floor: number;
  widthMm: number;
  heightMm: number;
  mapType?: string;
}

export interface MapNode {
  id: string;
  subMapId: string;
  kind: NodeKind;
  xMm: number;
  yMm: number;
  zMm?: number;
  row?: number;
  rack?: number;
  level?: number;
  pairCode?: string;
}

export interface MapEdge {
  id: string;
  subMapId: string;
  from: string;
  to: string;
  bidirectional: boolean;
  lengthMm?: number;
  maxSpeedMmps?: number;
}

export interface MapZone {
  id: string;
  subMapId: string;
  name: string;
  kind: ZoneKind;
  safetyZone?: string;
  polygon: Point2D[];
}

export interface AffineFrame {
  id: string;
  deviceClass: string;
  txMm: number;
  tyMm: number;
  tzMm: number;
  rotDeg: number;
  scaleX: number;
  scaleY: number;
}

export interface FactoryMap {
  id: string;
  site: string;
  name: string;
  version: number;
  status: MapStatus;
  subMaps: SubMap[];
  nodes: MapNode[];
  edges: MapEdge[];
  zones: MapZone[];
  frames: AffineFrame[];
  createdAt: string;
  updatedAt: string;
  publishedAt?: string;
}

export interface MapSummary {
  id: string;
  site: string;
  name: string;
  version: number;
  status: MapStatus;
  nodeCount: number;
  edgeCount: number;
  zoneCount: number;
  updatedAt: string;
  publishedAt?: string;
}

export interface GenerateMapRequest {
  site?: string;
  name?: string;
  asrsBays?: number;
  asrsLevels?: number;
  shuttleCols?: number;
  shuttleRows?: number;
  shuttleFloors?: number;
  pitchMm?: number;
  asrsOffsetXMm?: number;
  safetyZoneName?: string;
  publish?: boolean;
}
