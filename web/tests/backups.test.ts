import { describe, expect, it, vi } from 'vitest';
import backupFormSource from '../src/routes/backups/BackupFormDialog.svelte?raw';
import backupsPageSource from '../src/routes/backups/+page.svelte?raw';
import scheduleFieldsSource from '../src/lib/components/ScheduleFields.svelte?raw';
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
		tags: ['nightly'],
		retention: { keep_last: 7 },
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

describe('backup form UX source contracts', () => {
	it('embeds cron fields and shows repository names only', () => {
		expect(backupFormSource).toContain('ScheduleFields');
		expect(backupFormSource).toContain('{repository.name}</option>');
		expect(backupFormSource).not.toContain('{repository.name} · {repository.type}');
	});

	it('requires selecting an existing Source and guides to /sources when none exist', () => {
		expect(backupFormSource).toContain('sourceId');
		expect(backupFormSource).toContain('sources');
		expect(backupFormSource).toContain('No sources available');
		expect(backupFormSource).toContain('href="/sources"');
		expect(backupFormSource).toContain('sources.length === 0');
		expect(backupFormSource).not.toContain('backup-sources');
		expect(backupFormSource).not.toContain('One absolute path per line');
	});

	it('defaults to the first repository and removes the placeholder option', () => {
		expect(backupFormSource).not.toContain('Select a repository');
		expect(backupFormSource).toContain('selectedSource?.name');
		expect(backupFormSource).not.toContain('<Select.Value');
		expect(backupFormSource).toContain('repositories[0]?.id');
		expect(backupFormSource).toContain('No repositories available');
		expect(backupFormSource).toContain('repositories.length === 0 || sources.length === 0');
	});

	it('hides the schedule Enabled checkbox and marks required labels', () => {
		expect(backupFormSource).toContain('defaultTimezone');
		expect(backupFormSource).toContain('showEnabled={false}');
		expect(backupFormSource).not.toContain('lockEnabled');
		expect(backupFormSource).toContain('enabled: true');
		expect(backupFormSource).toContain('text-rose-500');
		expect(scheduleFieldsSource).toContain('showEnabled = true');
		expect(scheduleFieldsSource).toContain('{#if showEnabled}');
		expect(scheduleFieldsSource).toContain('Cron expression');
		expect(scheduleFieldsSource).toContain('text-rose-500');
		expect(scheduleFieldsSource).toContain('required={required}');
	});

	it('guards async defaultTimezone/repository/source updates from resetting edits', () => {
		expect(backupFormSource).toContain('lastLoadedKey');
		expect(backupFormSource).toContain('untrack');
		expect(backupFormSource).toContain('timezoneManuallyEdited');
		expect(backupFormSource).toContain('onTimezoneInput');
		expect(backupFormSource).toContain('const firstRepoId = repositories[0]?.id');
		expect(backupFormSource).toContain("untrack(() => repoId) === ''");
		expect(backupFormSource).toContain('schedule = { ...untrack(() => schedule), timezone: resolved }');
		expect(backupFormSource).toContain('const firstSourceId = sources[0]?.id');
		expect(backupFormSource).toContain("untrack(() => sourceId) === ''");
	});

	it('loads default_timezone from /api/v1/state and displays bound source names', () => {
		expect(backupsPageSource).toContain('/api/v1/state');
		expect(backupsPageSource).toContain('data.default_timezone');
		expect(backupsPageSource).toContain('resolveDefaultTimezone');
		expect(backupsPageSource).toContain('sourceName');
		expect(backupsPageSource).toContain('boundSourcePaths');
		expect(backupsPageSource).toContain('sources={backupsState.sources}');
		expect(backupsPageSource).toContain('/sources');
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
