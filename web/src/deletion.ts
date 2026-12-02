import type { Deletion } from './api'

/** Whether a deletion is still to happen, or happening. Mirrors
 *  library.DeletionStatus.Active in the Go code. */
export const isActive = (d: Deletion) => d.status === 'queued' || d.status === 'deleting'
