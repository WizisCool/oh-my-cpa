import { requestResponse } from '../../../shared/api/client';
import { createRunConnection } from './runConnection';

export const { reconnectRun, cancelRun, discoverRun } = createRunConnection(requestResponse);
