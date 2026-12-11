export type DeviceStatus = 'IDLE' | 'BUSY' | 'ERROR' | 'ESTOP';

export type CommandType =
  | 'MOVE'
  | 'LIFT'
  | 'INBOUND'
  | 'OUTBOUND'
  | 'CANCEL'
  | 'STOP'
  | 'ESTOP'
  | 'RESUME';

export interface DeviceRef {
  site: string;
  zone: string;
  class: string;
  id: string;
}

export interface Telemetry {
  deviceId: string;
  status: DeviceStatus;
  xMm: number;
  yMm: number;
  zMm?: number;
  lifted: boolean;
  battery: number;
  stopped: boolean;
  jobState?: string;
  errorCode?: string;
  ts: string;
}

export interface Device {
  ref: DeviceRef;
  online: boolean;
  telemetry?: Telemetry;
  lastSeen: string;
}

export interface Ack {
  commandId: string;
  deviceId: string;
  accepted: boolean;
  reason?: string;
  ts: string;
}

export interface SafetyResult {
  zone: string;
  reason: string;
  total: number;
  stopped: number;
  pending?: string[];
  elapsedMs: number;
  complete: boolean;
  ts: string;
}

export interface PlatformEvent {
  kind: 'ack' | 'safety_result';
  ack?: Ack;
  safety?: SafetyResult;
  ts: string;
}

export interface CommandRequest {
  type: CommandType;
  params?: Record<string, unknown>;
}
