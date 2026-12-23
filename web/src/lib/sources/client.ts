/**
 * Sources client swap point.
 *
 * Wave 1B default factory returns the module-local mock client. Wave 2
 * replaces only this factory body with the real OpenAPI adapter returning the
 * same `SourcesApi` interface; pages and components stay untouched.
 */
import { createMockSourcesApi } from './mock';
import type { SourcesApi } from './flow';

export type {
	CreateSourceRequest,
	FsTreeEntry,
	FsTreeResponse,
	Source,
	SourceBackupRef,
	SourceDraft,
	SourceFormValues,
	SourcePayload,
	SourcesApi,
	UpdateSourceRequest
} from './flow';

export function createSourcesApi(): SourcesApi {
	// Wave 2 integration point: return createOpenApiSourcesApi() here.
	return createMockSourcesApi();
}
