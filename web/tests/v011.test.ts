import { describe, expect, it, vi } from 'vitest';
import { parseBackupLog } from '../src/lib/backups/v3/log';
import {
	activityOperationKind,
	activityRunDestination,
	activityRunKindLabelKey,
	auditStatusMeta
} from '../src/lib/runs/activity';
import { snapshotRowKey } from '../src/lib/snapshots/flow';
import jobYamlBlockSource from '../src/lib/components/jobs/JobYamlBlock.svelte?raw';
import snapshotsPageSource from '../src/routes/snapshots/+page.svelte?raw';
import settingsPageSource from '../src/routes/settings/+page.svelte?raw';
import activityPageSource from '../src/routes/activity/+page.svelte?raw';
import activityKindChipSource from '../src/lib/runs/ActivityKindChip.svelte?raw';
import { en } from '../src/lib/i18n/en';
import { zhCN } from '../src/lib/i18n/zh-CN';

describe('v0.1.1 wave 2 unit coverage', () => {
	describe('#10 parseBackupLog', () => {
		it('parses restic --json summary and hides status progress lines', () => {
			const parsed = parseBackupLog([
				'{"message_type":"status","percent_done":0.25,"total_files":10}',
				'{"message_type":"status","percent_done":0.75,"total_files":10}',
				'{"message_type":"verbose_status","action":"new","item":"/data/file.txt"}',
				'{"message_type":"error","item":"/data/secret","message":"permission denied"}',
				'{"message_type":"summary","files_new":3,"files_changed":2,"files_unmodified":5,"files_deleted":1,"total_files_processed":10,"data_added":4096,"total_bytes_processed":65536,"total_duration":4.2,"snapshot_id":"abcdef1234567890"}'
			]);

			expect(parsed.hasStructuredOutput).toBe(true);
			expect(parsed.hiddenStatusCount).toBe(2);
			expect(parsed.summary).toEqual({
				snapshot_id: 'abcdef1234567890',
				files_new: 3,
				files_changed: 2,
				files_unmodified: 5,
				files_deleted: 1,
				total_files_processed: 10,
				data_added: 4096,
				total_bytes_processed: 65536,
				total_duration_seconds: 4.2
			});
			expect(parsed.entries).toEqual([
				{ kind: 'info', text: 'new: /data/file.txt' },
				{ kind: 'error', text: '/data/secret: permission denied' }
			]);
		});

		it('handles empty, plain-text, legacy, and truncated/malformed JSON gracefully', () => {
			expect(parseBackupLog([])).toEqual({
				hasStructuredOutput: false,
				summary: null,
				entries: [],
				hiddenStatusCount: 0
			});

			const mixed = parseBackupLog([
				'',
				'   ',
				'[ADD ] /data/a.txt',
				'[ERR ] failed reading b.txt',
				'{truncated json',
				'{"message_type":"exit_error","code":3,"message":"incomplete snapshot"}',
				'plain fallback line'
			]);
			expect(mixed.hasStructuredOutput).toBe(true);
			expect(mixed.summary).toBeNull();
			expect(mixed.hiddenStatusCount).toBe(0);
			expect(mixed.entries).toEqual([
				{ kind: 'add', text: '[ADD ] /data/a.txt' },
				{ kind: 'error', text: '[ERR ] failed reading b.txt' },
				{ kind: 'text', text: '{truncated json' },
				{ kind: 'error', text: 'incomplete snapshot' },
				{ kind: 'text', text: 'plain fallback line' }
			]);
		});
	});

	describe('#14 approval audit semantics', () => {
		it('distinguishes job.approve and job.reject from generic succeeded', () => {
			expect(
				auditStatusMeta('succeeded', { action: 'job.approve', detail: { decision: 'approved' } })
			).toEqual({ tone: 'success', labelKey: 'activity.audit.status.approved' });

			expect(
				auditStatusMeta('succeeded', { action: 'job.reject', detail: { decision: 'rejected' } })
			).toEqual({ tone: 'warning', labelKey: 'activity.audit.status.rejected' });

			expect(
				auditStatusMeta('failed', { action: 'job.reject', detail: { decision: 'rejected' } })
			).toEqual({ tone: 'danger', labelKey: 'activity.audit.status.failed' });

			expect(auditStatusMeta('succeeded', { action: 'repo.create', detail: {} })).toEqual({
				tone: 'success',
				labelKey: 'activity.audit.status.succeeded'
			});
		});
	});

	describe('#5 unlock activity & maintenance log', () => {
		it('classifies unlock operation, localizes kind chip, and links it to the repository page', () => {
			expect(activityOperationKind('unlock')).toBe('unlock');
			expect(activityRunKindLabelKey('unlock')).toBe('activity.runs.kind.unlock');
			expect(en['activity.runs.kind.unlock']).toBe('Unlock');
			expect(zhCN['activity.runs.kind.unlock']).toBe('解除锁定');
			expect(activityKindChipSource).toContain('activityRunKindLabelKey(activityRunKind(item))');
			expect(activityKindChipSource).not.toContain('switch (kind)');
			expect(
				activityRunDestination({
					id: 'run-unlock-1',
					kind: 'unlock',
					operation: 'unlock',
					status: 'completed',
					target_type: 'repository',
					target_id: 'repo-1',
					target_name: 'local-vault',
					backup_id: null,
					job_id: null,
					run_number: null,
					cancelable: false,
					has_log: true,
					started_at: '2026-12-25T10:00:00Z',
					finished_at: null,
					error: '',
					steps_count: 0,
					step_operations: []
				})
			).toBe('/repositories/repo-1');
		});

		it('reads the latest check or unlock run log in real repository adapter', async () => {
			const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
				const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
				if (url.includes('/api/v1/runs?')) {
					return new Response(
						JSON.stringify({
							runs: [
								{ id: 'run-backup', operation: 'backup', status: 'completed', started_at: '2026-12-25T10:02:00Z' },
								{ id: 'run-unlock', operation: 'unlock', status: 'completed', started_at: '2026-12-25T10:01:00Z' },
								{ id: 'run-check', operation: 'check', status: 'completed', started_at: '2026-12-25T10:00:00Z' }
							]
						}),
						{ status: 200, headers: { 'content-type': 'application/json' } }
					);
				}
				if (url.includes('/api/v1/runs/run-unlock/log')) {
					return new Response(
						JSON.stringify({
							run_id: 'run-unlock',
							available: true,
							content: 'successfully removed 1 locks',
							size_bytes: 28
						}),
						{ status: 200, headers: { 'content-type': 'application/json' } }
					);
				}
				return new Response('{}', { status: 404, headers: { 'content-type': 'application/json' } });
			});

			vi.resetModules();
			vi.stubEnv('VITE_API_BASE_URL', 'http://drey.test');
			vi.stubGlobal('fetch', fetchMock);
			try {
				const { createOpenApiRepositoriesApi } = await import('../src/lib/repositories/real');
				const api = createOpenApiRepositoriesApi();
				const log = await api.getMaintenanceLog('repo-1');
				expect(log).toEqual({
					run_id: 'run-unlock',
					available: true,
					content: 'successfully removed 1 locks',
					size_bytes: 28
				});
			} finally {
				vi.unstubAllGlobals();
				vi.unstubAllEnvs();
			}
		});
	});

	describe('template regression assertions', () => {
		it('#13 JobYamlBlock renders inline spans with single newlines (no block + newline double break)', () => {
			expect(jobYamlBlockSource).not.toContain('class="block min-w-max"');
			expect(jobYamlBlockSource).toContain("{'\\n'}");
		});

		it('#4 snapshots list uses composite repo_id:id key', () => {
			expect(snapshotRowKey({ repo_id: 'repo-a', id: 'snap-1' })).toBe('repo-a:snap-1');
			expect(snapshotRowKey({ repo_id: 'repo-b', id: 'snap-1' })).toBe('repo-b:snap-1');
			expect(snapshotsPageSource).toContain('snapshotRowKey(snapshot)');
		});

		it('#16 settings and activity tabs push history via goto without replaceState', () => {
			expect(settingsPageSource).toContain('goto(');
			expect(settingsPageSource).not.toContain('window.history.replaceState');
			expect(activityPageSource).toContain('goto(');
			expect(activityPageSource).not.toContain('replaceState: true');
		});
	});
});
