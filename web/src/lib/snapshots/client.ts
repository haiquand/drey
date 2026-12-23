/**
 * Snapshots client swap point.
 *
 * Wave 1B serves the module-local mock so the UI is fully exercisable and
 * testable without Wave 1A's backend. Wave 2 replaces the factory body with a
 * real OpenAPI adapter returning the same `SnapshotsApi` interface; no page or
 * component imports `mock.ts` directly.
 */
import { createMockSnapshotsApi } from './mock';
import type { SnapshotsApi } from './flow';

export type {
	OfflineRepo,
	SnapshotBackupOption,
	SnapshotListItem,
	SnapshotListPage,
	SnapshotListQuery,
	SnapshotOrigin,
	SnapshotRepoOption,
	SnapshotRunLog,
	SnapshotRunSummary,
	SnapshotTreeNode,
	SnapshotTreeResponse,
	SnapshotUnlockResult,
	SnapshotsApi
} from './flow';

/** Default snapshots client factory used by pages. */
export function createSnapshotsApi(): SnapshotsApi {
	// Wave 2 integration point: return createOpenApiSnapshotsApi() here.
	return createMockSnapshotsApi();
}
