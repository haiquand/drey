import { describe, expect, it, vi } from 'vitest';
import backupsPageSource from '../src/routes/backups/+page.svelte?raw';
import backupDetailSource from '../src/routes/backups/[id]/+page.svelte?raw';
import backupEditorSource from '../src/lib/components/backups/BackupEditor.svelte?raw';
import newBackupPageSource from '../src/routes/backups/new/+page.svelte?raw';
import configBackupPageSource from '../src/routes/backups/[id]/config/+page.svelte?raw';
import {
	boundSourcePaths,
	buildBackupPayload,
	createBackup,
	createBackupsState,
	deleteBackup,
	emptyBackupForm,
	loadBackups,
	backupToForm,
	repositoryName,
	retentionSummary,
	runBackup,
	sourceName,
	updateBackup,
	type Backup,
	type BackupApi,
	type BackupFormValues,
	type Repository,
	type Run,
	type Source
} from '../src/lib/backups/flow';
import { resolveDefaultTimezone, scheduleToForm } from '../src/lib/schedule';

const CREATED_AT = '2026-01-02T03:04:05Z';

function repository(overrides: Partial<Repository> = {}): Repository {
	return {
		id: 'repo-1',
		name: 'prod',
		type: 'local',
		location: '/srv/restic/prod',
		managed_by: 'ui',
		origin: 'init',
		password: '***',
		created_at: CREATED_AT,
		updated_at: CREATED_AT,
		...overrides
	};
}

function source(overrides: Partial<Source> = {}): Source {
	return {
		id: 'source-1',
		name: 'personal-data',
		paths: ['/home/drey/documents', '/srv/data'],
		excludes: ['*.tmp'],
		managed_by: 'ui',
		created_at: CREATED_AT,
		updated_at: CREATED_AT,
		...overrides
	};
}

function backup(overrides: Partial<Backup> = {}): Backup {
	return {
		id: 'backup-1',
		name: 'nightly',
		repo_id: 'repo-1',
		source_id: 'source-1',
		managed_by: 'ui',
		sources: ['/home/drey/documents', '/srv/data'],
		excludes: ['*.tmp'],
		iexcludes: [],
		exclude_files: [],
		exclude_caches: false,
		exclude_if_present: [],
		exclude_larger_than: '',
		one_file_system: false,
		host: '',
		compression: 'auto',
		skip_if_unchanged: false,
		limit_upload: 0,
		limit_download: 0,
		read_concurrency: 0,
		tags: ['nightly'],
		retention: { keep_last: 7 },
		last_run_status: 'never_run',
		last_snapshot_id: '',
		last_snapshot_size: 0,
		created_at: CREATED_AT,
		updated_at: CREATED_AT,
		...overrides
	};
}

function run(overrides: Partial<Run> = {}): Run {
	return {
		id: 'run-1',
		backup_id: 'backup-1',
		repo_id: 'repo-1',
		operation: 'backup',
		status: 'running',
		summary: {},
		started_at: CREATED_AT,
		cancelable: true,
		...overrides
	};
}

function form(overrides: Partial<BackupFormValues> = {}): BackupFormValues {
	return {
		name: 'nightly',
		repoId: 'repo-1',
		sourceId: 'source-1',
		tags: 'nightly, home',
		retention: {
			keepLast: '7',
			keepDaily: '14',
			keepWeekly: '',
			keepMonthly: '6',
			keepYearly: ''
		},
		schedule: {
			enabled: true,
			cronExpr: '0 2 * * *',
			timezone: 'UTC',
			overlapPolicy: 'skip'
		},
		...overrides
	};
}

function createFakeApi(
	repositories: Repository[] = [repository()],
	backups: Backup[] = [backup()],
	sources: Source[] = [source()]
): BackupApi {
	let counter = backups.length;
	return {
		listRepositories: vi.fn(async () => repositories.map((item) => ({ ...item }))),
		listSources: vi.fn(async () => sources.map((item) => ({ ...item }))),
		listBackups: vi.fn(async () => backups.map((item) => ({ ...item }))),
		createBackup: vi.fn(async (input) =>
			backup({
				id: `created-${++counter}`,
				name: input.name,
				repo_id: input.repo_id ?? '',
				source_id: input.source_id ?? '',
				sources: input.sources ?? [],
				excludes: input.excludes ?? [],
				tags: input.tags ?? [],
				retention: input.retention ?? {}
			})
		),
		updateBackup: vi.fn(async (id, input) =>
			backup({
				id,
				name: input.name ?? 'nightly',
				repo_id: input.repo_id ?? 'repo-1',
				source_id: input.source_id ?? 'source-1',
				sources: input.sources ?? [],
				excludes: input.excludes ?? [],
				tags: input.tags ?? [],
				retention: input.retention ?? {}
			})
		),
		deleteBackup: vi.fn(async () => undefined),
		startBackup: vi.fn(async () => run())
	};
}

describe('backup validation and payload mapping', () => {
	it('binds a Source and maps tags, retention and schedule into the API payload', () => {
		const result = buildBackupPayload(
			form({
				name: '  nightly-home  ',
				repoId: ' repo-1 ',
				sourceId: ' source-1 ',
				tags: 'nightly, home\nprod'
			})
		);

		expect(result).toEqual({
			ok: true,
			payload: {
				name: 'nightly-home',
				repo_id: 'repo-1',
				source_id: 'source-1',
				tags: ['nightly', 'home', 'prod'],
				retention: { keep_last: 7, keep_daily: 14, keep_monthly: 6 },
				schedule: {
					enabled: true,
					cron_expr: '0 2 * * *',
					timezone: 'UTC',
					overlap_policy: 'skip'
				}
			}
		});
	});

	it('rejects missing required fields before calling the API', async () => {
		expect(buildBackupPayload(form({ name: '  ' }))).toEqual({
			ok: false,
			error: 'Backup name is required.'
		});
		expect(buildBackupPayload(form({ repoId: '' }))).toEqual({
			ok: false,
			error: 'Choose a repository for this backup.'
		});
		expect(buildBackupPayload(form({ sourceId: '  ' }))).toEqual({
			ok: false,
			error: 'Choose a source for this backup.'
		});

		const api = createFakeApi();
		const state = createBackupsState();
		const created = await createBackup(state, api, form({ name: '' }));
		expect(created).toBeNull();
		expect(state.error).toBe('Backup name is required.');
		expect(api.createBackup).not.toHaveBeenCalled();
	});

	it('always forces the backup cron schedule enabled on submit', () => {
		const result = buildBackupPayload(
			form({
				schedule: {
					enabled: false,
					cronExpr: '0 2 * * *',
					timezone: 'UTC',
					overlapPolicy: 'skip'
				}
			})
		);
		expect(result.ok).toBe(true);
		if (!result.ok) return;
		expect(result.payload.schedule.enabled).toBe(true);

		const mapped = backupToForm(
			backup({
				schedule: {
					enabled: false,
					cron_expr: '0 2 * * *',
					timezone: 'UTC',
					overlap_policy: 'skip'
				}
			})
		);
		expect(mapped.schedule.enabled).toBe(true);
	});

	it('rejects control-character tags and invalid retention values', () => {
		expect(buildBackupPayload(form({ tags: 'nightly\u0000bad' }))).toEqual({
			ok: false,
			error: 'Tags must not contain control characters.'
		});
		expect(
			buildBackupPayload(
				form({ retention: { ...emptyBackupForm().retention, keepLast: '-2' } })
			)
		).toEqual({ ok: false, error: 'Keep last must be a positive whole number.' });
	});

	it('accepts numeric and null retention values from number inputs', () => {
		const values = {
			keepLast: 7,
			keepDaily: null,
			keepWeekly: undefined,
			keepMonthly: '6',
			keepYearly: ''
		};

		expect(() => buildBackupPayload(form({ retention: values }))).not.toThrow();
		const result = buildBackupPayload(form({ retention: values }));
		expect(result.ok).toBe(true);
		if (!result.ok) return;
		expect(result.payload.retention).toEqual({ keep_last: 7, keep_monthly: 6 });
	});

	it('prefills forms and renders retention summaries', () => {
		const values = backupToForm(
			backup({
				source_id: 'source-1',
				excludes: null,
				tags: null,
				retention: { keep_last: 7, keep_daily: 14, keep_monthly: 6 }
			})
		);
		expect(values.sourceId).toBe('source-1');
		expect(values.tags).toBe('');
		expect(values.retention.keepLast).toBe('7');
		expect(retentionSummary({ keep_last: 7, keep_daily: 14, keep_monthly: 6 })).toBe(
			'last 7 · daily 14 · monthly 6'
		);
		expect(retentionSummary({})).toBe('No retention policy');
	});
});

describe('Backups V3 source contracts', () => {
	it('renders the Backups list with the exact six columns and no banned controls', () => {
		for (const label of [
			'backups.list.table.backup',
			'backups.list.table.schedule',
			'backups.list.table.nextRun',
			'backups.list.table.lastSnapshot',
			'backups.list.table.enabled',
			'backups.list.table.run'
		]) {
			expect(backupsPageSource).toContain(label);
		}
		expect(backupsPageSource).toContain('PauseAllConfirm');
		expect(backupsPageSource).toContain('GitOpsBadge');
		expect(backupsPageSource).toContain('BackupStatusBadge');
		expect(backupsPageSource).toContain("href=\"/backups/new\"");
		expect(backupsPageSource).not.toContain('Backup jobs');
		expect(backupsPageSource).not.toContain('MoreHorizontal');
		expect(backupsPageSource).not.toContain('SearchIcon');
		expect(backupsPageSource).not.toContain('pagination');
		expect(backupsPageSource).not.toContain('sheet');
	});

	it('keeps row navigation while stopping switch and run propagation', () => {
		expect(backupsPageSource).toContain('onclick={() => openBackup(backup)}');
		expect(backupsPageSource).toContain('event.stopPropagation()');
		expect(backupsPageSource).toContain('backups.list.failedAt');
		expect(backupsPageSource).toContain('formatScheduleShort');
		expect(backupsPageSource).toContain('retentionShortSummary');
		expect(backupsPageSource).toContain('preferences.formatTooltip');
		expect(backupsPageSource).toContain('href={`/backups/${encodeURIComponent(backup.id)}`}');
		expect(backupsPageSource).not.toContain('tabindex={0}');
		expect(backupsPageSource).toContain('resolveBackupDisplayStatus');
		expect(backupsPageSource).toContain('matchesBackupListFilter');
		expect(backupsPageSource).toContain('summarizeBackupListStatuses');
		expect(backupsPageSource).toContain('backups.list.filter.warning');
	});

	it('renders the detail page with breadcrumb, 3 latest-run cards, log stream and collapsed snapshots', () => {
		expect(backupDetailSource).toContain('Breadcrumb.Root');
		expect(backupDetailSource).toContain('backups.detail.card.lastRun');
		expect(backupDetailSource).toContain('backups.detail.card.snapshotSize');
		expect(backupDetailSource).toContain('backups.detail.card.nextScheduled');
		expect(backupDetailSource).toContain('streamRunLog');
		expect(backupDetailSource).toContain('getRunLog');
		expect(backupDetailSource).toContain('backups.detail.log.copySuccess');
		expect(backupDetailSource).toContain('backups.detail.snapshots.title');
		expect(backupDetailSource).toContain('DeleteBackupConfirm');
		expect(backupDetailSource).toContain('api.getState()');
		expect(backupDetailSource).toContain('state.backups_paused');
		expect(backupDetailSource).toContain('resolveBackupDisplayStatus');
		expect(backupDetailSource).toContain('runDisplayStatus');
		expect(backupDetailSource).not.toContain('heartbeat');
		expect(backupDetailSource).not.toContain('Sheet');
		expect(backupDetailSource).not.toContain('{backup.id}');
		expect(backupDetailSource).not.toContain('{backup.uuid}');
	});

	it('renders the 4K-safe editor with retention numeric guard, dirty guard and read-only YAML', () => {
		expect(backupEditorSource).toContain('xl:grid-cols-[minmax(0,1fr)_390px]');
		expect(backupEditorSource).toContain('gap-6 items-start');
		expect(backupEditorSource).toContain('xl:sticky xl:top-6');
		expect(backupEditorSource).toContain('beforeNavigate');
		expect(backupEditorSource).toContain('draftToCanonicalYaml');
		expect(backupEditorSource).toContain('DeleteBackupConfirm');
		expect(backupEditorSource).toContain('parseCronPreview');
		expect(backupEditorSource).toContain('Command.Root');
		expect(backupEditorSource).toContain('overlapOptions');
		expect(backupEditorSource).toContain('inputmode="numeric"');
		expect(backupEditorSource).not.toContain('type="number"');
		expect(backupEditorSource).toContain('copyYaml');
		expect(backupEditorSource).toContain('backups.config.action.unsaved');
		expect(backupEditorSource).toContain('backups.config.yaml.copySuccess');
		expect(backupEditorSource).not.toContain('contenteditable');
		expect(backupEditorSource).not.toContain('Textarea');
		expect(backupEditorSource).not.toContain('Sheet');
	});

	it('mounts the editor for new and config routes', () => {
		expect(newBackupPageSource).toContain('<BackupEditor mode="new"');
		expect(configBackupPageSource).toContain('<BackupEditor mode="config"');
		expect(configBackupPageSource).toContain('{#key backupId}');
	});
});

describe('backup schedule defaults and timezone resolution', () => {
	it('creates enabled-by-default schedules and prefills the resolved timezone', () => {
		const values = emptyBackupForm('repo-1', 'Europe/Berlin', 'source-1');
		expect(values.repoId).toBe('repo-1');
		expect(values.sourceId).toBe('source-1');
		expect(values.schedule).toEqual({
			enabled: true,
			cronExpr: '',
			timezone: 'Europe/Berlin',
			overlapPolicy: 'skip'
		});
	});

	it('resolves server timezone with Local, invalid, browser and UTC fallbacks', () => {
		expect(resolveDefaultTimezone('America/New_York', 'Europe/Berlin')).toBe('America/New_York');
		expect(resolveDefaultTimezone('Local', 'Europe/Berlin')).toBe('Europe/Berlin');
		expect(resolveDefaultTimezone('', 'Europe/Berlin')).toBe('Europe/Berlin');
		expect(resolveDefaultTimezone('Not/A_Zone', 'Europe/Berlin')).toBe('Europe/Berlin');
		expect(resolveDefaultTimezone('Local', 'Local')).toBe('UTC');
		expect(resolveDefaultTimezone('Not/A_Zone', 'Also/Invalid')).toBe('UTC');
	});
});

describe('embedded backup schedule', () => {
	it('maps and builds active cron schedules', () => {
		const values = form({
			schedule: {
				enabled: true,
				cronExpr: '0 2 * * *',
				timezone: 'Europe/Berlin',
				overlapPolicy: 'queue'
			}
		});
		const result = buildBackupPayload(values);
		expect(result.ok).toBe(true);
		if (!result.ok) return;
		expect(result.payload.schedule).toEqual({
			enabled: true,
			cron_expr: '0 2 * * *',
			timezone: 'Europe/Berlin',
			overlap_policy: 'queue'
		});

		const sourceBackup = backup({
			schedule: {
				enabled: true,
				cron_expr: '30 1 * * *',
				timezone: 'UTC',
				overlap_policy: 'skip'
			}
		});
		expect(scheduleToForm(sourceBackup.schedule)).toEqual({
			enabled: true,
			cronExpr: '30 1 * * *',
			timezone: 'UTC',
			overlapPolicy: 'skip'
		});
	});

	it('rejects invalid cron and timezone values', () => {
		expect(
			buildBackupPayload(
				form({
					schedule: {
						enabled: true,
						cronExpr: '@daily',
						timezone: 'UTC',
						overlapPolicy: 'skip'
					}
				})
			)
		).toEqual({ ok: false, error: expect.stringContaining('@daily') });
		expect(
			buildBackupPayload(
				form({
					schedule: {
						enabled: true,
						cronExpr: '* * * * *',
						timezone: 'Nowhere/City',
						overlapPolicy: 'skip'
					}
				})
			)
		).toEqual({ ok: false, error: expect.stringContaining('Unknown timezone') });
	});
});

describe('backup management flow', () => {
	it('loads backups, repositories and sources sorted by name', async () => {
		const api = createFakeApi(
			[repository({ id: 'repo-2', name: 'archive' }), repository()],
			[backup({ id: 'backup-2', name: 'weekly' }), backup()],
			[source({ id: 'source-2', name: 'media' }), source()]
		);
		const state = createBackupsState();

		await loadBackups(state, api);

		expect(state.loading).toBe(false);
		expect(state.repositories.map((item) => item.name)).toEqual(['archive', 'prod']);
		expect(state.backups.map((item) => item.name)).toEqual(['nightly', 'weekly']);
		expect(state.sources.map((item) => item.name)).toEqual(['media', 'personal-data']);
		expect(repositoryName(state.repositories, 'repo-2')).toBe('archive');
		expect(sourceName(state.sources, 'source-1')).toBe('personal-data');
		expect(boundSourcePaths(state.sources, state.backups[0])).toEqual([
			'/home/drey/documents',
			'/srv/data'
		]);
	});

	it('creates, edits and deletes a backup bound to a source', async () => {
		const api = createFakeApi();
		const state = createBackupsState();
		await loadBackups(state, api);

		const created = await createBackup(state, api, form({ name: 'weekly' }));
		expect(api.createBackup).toHaveBeenCalledWith(
			expect.objectContaining({ name: 'weekly', repo_id: 'repo-1', source_id: 'source-1' })
		);
		expect(created?.name).toBe('weekly');
		expect(state.backups.map((item) => item.name)).toEqual(['nightly', 'weekly']);

		const updated = await updateBackup(state, api, 'backup-1', form({ name: 'nightly-v2' }));
		expect(api.updateBackup).toHaveBeenCalledWith(
			'backup-1',
			expect.objectContaining({ name: 'nightly-v2', source_id: 'source-1' })
		);
		expect(updated?.name).toBe('nightly-v2');
		expect(state.backups.find((item) => item.id === 'backup-1')?.name).toBe('nightly-v2');

		const deleted = await deleteBackup(state, api, 'backup-1');
		expect(deleted).toBe(true);
		expect(api.deleteBackup).toHaveBeenCalledWith('backup-1');
		expect(state.backups.some((item) => item.id === 'backup-1')).toBe(false);
	});

	it('triggers a backup and returns the queued run', async () => {
		const api = createFakeApi();
		const state = createBackupsState();

		const queued = await runBackup(state, api, 'backup-1');

		expect(api.startBackup).toHaveBeenCalledWith('backup-1');
		expect(queued?.id).toBe('run-1');
		expect(state.runningBackupId).toBeNull();
		expect(state.error).toBeNull();
	});

	it('surfaces backup errors without leaving the backup stuck running', async () => {
		const api = createFakeApi();
		vi.mocked(api.startBackup).mockRejectedValueOnce(new Error('backup has no sources'));
		const state = createBackupsState();

		const queued = await runBackup(state, api, 'backup-1');

		expect(queued).toBeNull();
		expect(state.runningBackupId).toBeNull();
		expect(state.error).toBe('backup has no sources');
	});
});
