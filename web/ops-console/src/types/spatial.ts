export type MapStatus = 'DRAFT' | 'PUBLISHED' | 'ARCHIVED';
export type ZoneKind = 'SAFE_AREA' | 'NO_GO' | 'SPEED_LIMIT';
export type LocationKind =
  | 'RACK_SLOT'
  | 'HANDOVER'
  | 'WORKSTATION'
  | 'CHARGER'
  | 'DOOR'
  | 'ELEVATOR_DOOR'
  | 'BUFFER';
export type DoorSide = 'FRONT' | 'BACK';
export type ControlMode = 'DIRECT' | 'VENDOR_MANAGED';
export type CalibrationMode = 'CALIBRATED' | 'MANUAL_RIGID';

export interface Point2D {
  x: number;
  y: number;
}

export interface Point3D {
  x: number;
  y: number;
  z: number;
}

export interface Matrix2D {
  a: number;
  b: number;
  tx: number;
  c: number;
  d: number;
  ty: number;
}

export interface ControlPoint {
  local: Point2D;
  world: Point2D;
}

export interface LayerFrame {
  deviceId?: string;
  floorId: string;
  calibrationMode: CalibrationMode;
  matrix: Matrix2D;
  tzMm?: number;
  controlPoints?: ControlPoint[];
  rmsErrorMm?: number;
  maxErrorMm?: number;
  maxAllowedErrorMm?: number;
  calibratedAt?: string;
}

// ---- Tier 1: Site Master Map ----

export interface WarehousePlacement {
  warehouseId: string;
  name: string;
  originWorld: Point3D;
  rotDeg: number;
}

export interface SiteMap {
  id: string;
  siteId: string;
  name: string;
  version: number;
  status: MapStatus;
  warehouses: WarehousePlacement[];
  createdAt: string;
  updatedAt: string;
  publishedAt?: string;
}

export interface SiteMapSummary {
  id: string;
  siteId: string;
  name: string;
  version: number;
  status: MapStatus;
  warehouseCount: number;
  updatedAt: string;
  publishedAt?: string;
}

// ---- Tier 2: Warehouse Physical Map ----

export interface Dimensions3D {
  lengthMm: number;
  widthMm: number;
  heightMm: number;
}

export interface Floor {
  id: string;
  name: string;
  floor: number;
  zMm: number;
  widthMm: number;
  heightMm: number;
  originOffset?: Point2D;
  rotDeg?: number;
}

export interface Location {
  id: string;
  floorId: string;
  kind: LocationKind;
  xMm: number;
  yMm: number;
  zMm: number;
  approachDegs: number[];
  sizeMm: Dimensions3D;
  maxPayloadKg: number;
  enabled: boolean;
}

export interface ElevatorDoor {
  floorId: string;
  locationId: string;
  side: DoorSide;
  zOffsetMm?: number;
}

export interface Elevator {
  id: string;
  deviceId?: string;
  doors: ElevatorDoor[];
}

export interface WarehouseZone {
  id: string;
  floorId: string;
  name: string;
  kind: ZoneKind;
  polygon: Point2D[];
}

// ---- Tier 3: Toggleable Device Layers ----

export interface PLCAddress {
  row?: number;
  rack?: number;
  level?: number;
  area?: number;
}

export interface LocationBinding {
  locationId: string;
  nodeId?: string;
  vendorStationId?: string;
  plcAddr?: PLCAddress;
}

export interface GraphNode {
  id: string;
  floorId: string;
  xMm: number;
  yMm: number;
}

export interface GraphEdge {
  id: string;
  floorId: string;
  from: string;
  to: string;
  shape?: string;
  bidirectional: boolean;
  lengthMm?: number;
  maxSpeedMmps?: number;
  maxWeightKg?: number;
  minWidthMm?: number;
}

export interface LayerGraph {
  nodes: GraphNode[];
  edges: GraphEdge[];
}

export interface DeviceLayer {
  id: string;
  name?: string;
  deviceClass: string;
  controlMode: ControlMode;
  enabled: boolean;
  frames: LayerFrame[];
  bindings: LocationBinding[];
  graph?: LayerGraph;
}

export interface WarehouseMap {
  id: string;
  warehouseId: string;
  name: string;
  version: number;
  status: MapStatus;
  floors: Floor[];
  locations: Location[];
  elevators: Elevator[];
  zones: WarehouseZone[];
  layers: DeviceLayer[];
  createdAt: string;
  updatedAt: string;
  publishedAt?: string;
}

export interface WarehouseMapSummary {
  id: string;
  warehouseId: string;
  name: string;
  version: number;
  status: MapStatus;
  locationCount: number;
  layerCount: number;
  zoneCount: number;
  updatedAt: string;
  publishedAt?: string;
}

export interface PublishWarehouseResponse {
  map: WarehouseMap;
  notice: string;
}

export interface GenerateWarehouseMapRequest {
  siteId?: string;
  name?: string;
  asrsBays?: number;
  asrsLevels?: number;
  shuttleCols?: number;
  shuttleRows?: number;
  floors?: number;
  pitchMm?: number;
  publish?: boolean;
}

export interface WarehouseLocationsResponse {
  warehouseId: string;
  version: number;
  publishedAt?: string;
  floors: Floor[];
  locations: Location[];
}
