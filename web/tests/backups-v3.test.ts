import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import backupEditorSource from '../src/lib/components/backups/BackupEditor.svelte?raw';
import { MockBackupsApi } from './fixtures/mock/backups';
import { MockAuthError, mockAuthApi, resetMockAuth, seedMockOwner } from './fixtures/mock/auth';
import {
	ApiError,
	isGitOpsManaged,
	isUiEditable,
	selectBackupRun
} from '../src/lib/backups/v3/model';
import {
	FAILED_BACKUP_STATUSES,
	isFailedBackupStatus,
	isPausedForSchedule,
	matchesBackupListFilter,
	resolveBackupDisplayStatus,
	runDisplayStatus,
	summarizeBackupListStatuses
} from '../src/lib/backups/v3/status';
import {
	cloneDraft,
	defaultOverlapFromSettings,
	draftFromBackup,
	draftToCanonicalYaml,
	draftToWriteInput,
	emptyDraft,
	isDraftDirty,
	nameValidationMessage,
	parseRetention,
	parseRetentionNumber,
	parseTags,
	retentionNaturalSummary,
	retentionShortSummary,
	validateBackupName,
	validateDraft,
	validateTag
} from '../src/lib/backups/v3/form';
import {
	cronDescription,
	cronNextRun,
	formatScheduleShort,
	listTimezones,
	parseCronPreview,
	timezoneOffsetLabel
} from '../src/lib/backups/v3/cron';
import {
	compactDuration,
	formatBytes,
	formatDuration,
	formatExactTooltip,
	formatRelativeTime,
	formatNumber
} from '../src/lib/backups/v3/format';
import {
	buildCanonicalYaml,
	tokenizeYamlLine,
	yamlTokenClass
} from '../src/lib/backups/v3/yaml';

const FIXED_NOW = Date.UTC(2026, 11, 22, 13, 0, 0);

describe('Backups V3 test fixture contract', () => {
	let api: MockBackupsApi;

	beforeEach(() => {
		api = new MockBackupsApi(FIXED_NOW);
	});

	afterEach(() => {
		api.reset(FIXED_NOW);
	});

	it('exposes the frozen state contract including backups_paused and version', async () => {
		const state = await api.getState();
		expect(state.backups_paused).toBe(false);
		expect(state.default_timezone).toBe('Asia/Shanghai');
		expect(state.version.component).toBe('drey-server');
		expect(state.backups).toHaveLength(5);
		expect(state.sources.length).toBeGreaterThan(0);
		expect(state.repositories.length).toBeGreaterThan(0);
		const gitops = state.backups.filter((backup) => isGitOpsManaged(backup.managed_by));
		expect(gitops).toHaveLength(1);
		expect(gitops[0].name).toBe('m5-backup');
		expect(state.backups.some((backup) => backup.status === 'failed')).toBe(true);
		expect(isUiEditable('git:config-sync')).toBe(false);
		expect(isUiEditable('ui')).toBe(true);
	});

	it('pauses/resumes UI-managed backups only and reports exact counts', async () => {
		const pause = await api.pauseAll();
		expect(pause).toEqual({
			paused: true,
			affected_count: 4,
			gitops_unaffected_count: 1
		});
		expect((await api.getState()).backups_paused).toBe(true);
		const backups = await api.listBackups();
		expect(backups.find((backup) => backup.name === 'm5-backup')?.schedule.enabled).toBe(true);

		const resume = await api.resumeAll();
		expect(resume).toEqual({ paused: false, affected_count: 4 });
		expect((await api.getState()).backups_paused).toBe(false);
	});

	it('enforces GitOps read-only mutations while allowing manual triggers', async () => {
		const gitops = (await api.listBackups()).find((backup) => isGitOpsManaged(backup.managed_by))!;
		await expect(api.setBackupEnabled(gitops.id, false)).rejects.toMatchObject({ status: 403 });
		await expect(api.deleteBackup(gitops.id)).rejects.toMatchObject({ status: 403 });
		await expect(
			api.updateBackup(gitops.id, {
				name: 'renamed',
				source_id: gitops.source_id,
				repo_id: gitops.repo_id,
				tags: [],
				retention: {},
				schedule: {
					enabled: true,
					cron_expr: '0 3 * * *',
					timezone: 'Asia/Shanghai',
					overlap_policy: 'skip'
				}
			})
		).rejects.toMatchObject({ status: 403 });

		const run = await api.startBackup(gitops.id);
		expect(run.status).toBe('running');
		expect((await api.getBackup(gitops.id)).status).toBe('running');
		await api.stopBackup(gitops.id);
		expect((await api.getBackup(gitops.id)).status).toBe('success');
	});

	it('creates, updates, toggles and deletes UI-managed backups with unique names', async () => {
		const state = await api.getState();
		const source = state.sources[0];
		const repo = state.repositories[0];
		const input = {
			name: 'new-nightly',
			source_id: source.id,
			repo_id: repo.id,
			tags: ['nightly'],
			retention: { keep_last: 3 },
			schedule: {
				enabled: true,
				cron_expr: '0 3 * * *',
				timezone: 'Asia/Shanghai',
				overlap_policy: 'skip' as const
			}
		};

		await expect(api.createBackup({ ...input, name: 'home-documents' })).rejects.toMatchObject({
			status: 409
		});

		const created = await api.createBackup(input);
		expect(created.name).toBe('new-nightly');
		expect(created.source_name).toBe(source.name);
		expect(created.repo_name).toBe(repo.name);
		expect(created.schedule.next_run_at).toBeTruthy();
		expect(created.managed_by).toBe('ui');

		const updated = await api.updateBackup(created.id, {
			...input,
			name: 'renamed-nightly',
			schedule: { ...input.schedule, enabled: false },
			retention: {}
		});
		expect(updated.name).toBe('renamed-nightly');
		expect(updated.schedule.enabled).toBe(false);
		expect(updated.schedule.next_run_at).toBeUndefined();
		expect(updated.status).toBe('paused');
		expect(updated.retention).toEqual({});

		const enabled = await api.setBackupEnabled(created.id, true);
		expect(enabled.schedule.enabled).toBe(true);
		expect(enabled.schedule.next_run_at).toBeTruthy();

		await api.deleteBackup(created.id);
		await expect(api.getBackup(created.id)).rejects.toMatchObject({ status: 404 });
	});

	it('streams running logs and serves historical run logs via GET fallback', async () => {
		const home = (await api.listBackups()).find((backup) => backup.name === 'home-documents')!;
		const historicalRunId = home.last_run!.id;

		const log = await api.getRunLog(historicalRunId);
		expect(log.available).toBe(true);
		expect(log.size_bytes).toBeGreaterThan(0);
		expect(log.content).toContain('[DONE]');

		const historicalEvents: string[] = [];
		await api.streamRunLog(historicalRunId, {
			onEvent: (event) => {
				if (event.type === 'log') historicalEvents.push(event.line);
				else if (event.type === 'done') historicalEvents.push(`DONE:${event.status}`);
				else historicalEvents.push(`ERROR:${event.message}`);
			}
		});
		expect(historicalEvents.some((line) => line.startsWith('DONE:success'))).toBe(true);
		expect(historicalEvents.some((line) => line.includes('[INFO] Starting backup'))).toBe(true);

		const run = await api.startBackup(home.id);
		expect(run.status).toBe('running');
		const liveEvents: string[] = [];
		const controller = new AbortController();
		const streamPromise = api.streamRunLog(run.id, {
			signal: controller.signal,
			onEvent: (event) => {
				if (event.type === 'log') liveEvents.push(event.line);
				else if (event.type === 'done') liveEvents.push(`DONE:${event.status}`);
				else liveEvents.push(`ERROR:${event.message}`);
			}
		});
		expect(liveEvents.some((line) => line.includes('[INFO] Starting backup'))).toBe(true);
		await api.stopBackup(home.id);
		await streamPromise;
		expect(liveEvents.some((line) => line.includes('[STOP]'))).toBe(true);
		expect(liveEvents.some((line) => line.startsWith('DONE:success'))).toBe(true);
	});

	it('exposes a historical job-triggered run with warnings, via Job metadata and selectable snapshot', async () => {
		const record = await api.getBackup('b1a2c3d4-1111-4f10-8e2a-1c9d0b44e202');
		expect(record.runs.length).toBeGreaterThanOrEqual(2);
		const historical = record.runs.find((run) => run.parent_job_run);
		expect(historical).toBeTruthy();
		expect(historical?.parent_job_run).toEqual({
			job_id: 'job-core',
			job_name: 'core-weekly-job',
			job_run_id: 'job-run-core-7',
			run_number: 7
		});
		expect(historical?.status).toBe('warning');
		expect(historical?.warnings).toEqual(['source path does not exist: /home/kai/old-archive']);
		expect(record.runs.find((run) => run.status === 'canceled')).toBeTruthy();
		expect(record.runs.find((run) => run.status === 'interrupted')).toBeTruthy();
		expect(runDisplayStatus('warning')).toBe('warning');
		expect(runDisplayStatus('canceled')).toBe('canceled');
		expect(runDisplayStatus('interrupted')).toBe('interrupted');
		expect(runDisplayStatus('success')).toBe('success');
		expect(runDisplayStatus('failed')).toBe('failed');
		const snapshot = record.snapshots.find(
			(entry) => entry.short_id === historical?.summary?.snapshot_id
		);
		expect(snapshot).toBeTruthy();

		const selected = selectBackupRun(record, historical!.id);
		expect(selected.historical).toBe(true);
		expect(selected.run?.id).toBe(historical!.id);
		expect(selectBackupRun(record, '').historical).toBe(false);
		expect(selectBackupRun(record, '').run?.id).toBe(record.last_run?.id);
		expect(selectBackupRun(record, 'missing-run').historical).toBe(false);

		const log = await api.getRunLog(historical!.id);
		expect(log.available).toBe(true);
		expect(log.content).toContain('[WARN] source path does not exist');
	});

	it('notifies subscribers on mutations', async () => {
		const listener = vi.fn();
		const unsubscribe = api.subscribe(listener);
		await api.pauseAll();
		expect(listener).toHaveBeenCalled();
		unsubscribe();
		const count = listener.mock.calls.length;
		await api.resumeAll();
		expect(listener.mock.calls.length).toBe(count);
	});
});

describe('Owner auth test fixture contract', () => {
	beforeEach(() => {
		resetMockAuth();
	});

	it('starts uninitialized and exposes auth status fields', async () => {
		const status = await mockAuthApi.status();
		expect(status).toEqual({
			initialized: false,
			auth_enabled: false,
			setup_token_required: false,
			authenticated: false,
			username: ''
		});
	});

	it('returns 401 for login before initialization', async () => {
		await expect(
			mockAuthApi.login({ username: 'owner', password: 'drey-owner-123' })
		).rejects.toMatchObject({ status: 401 });
	});

	it('validates setup, closes registration after init and authenticates cookie sessions', async () => {
		await expect(mockAuthApi.setup({ username: 'owner', password: 'short' })).rejects.toMatchObject({
			status: 400
		});
		const session = await mockAuthApi.setup({ username: 'owner', password: 'drey-owner-123' });
		expect(session).toEqual({ username: 'owner' });
		expect((await mockAuthApi.status()).authenticated).toBe(true);
		expect((await mockAuthApi.status()).username).toBe('owner');
		await expect(
			mockAuthApi.setup({ username: 'second', password: 'another-password' })
		).rejects.toBeInstanceOf(MockAuthError);
		await expect(
			mockAuthApi.setup({ username: 'second', password: 'another-password' })
		).rejects.toMatchObject({ status: 409 });
	});

	it('returns 401 for invalid credentials and invalidates sessions on logout', async () => {
		await seedMockOwner('owner', 'drey-owner-123');
		await expect(mockAuthApi.login({ username: 'owner', password: 'wrong' })).rejects.toMatchObject({
			status: 401
		});
		expect(await mockAuthApi.login({ username: 'owner', password: 'drey-owner-123' })).toEqual({
			username: 'owner'
		});
		expect((await mockAuthApi.status()).username).toBe('owner');
		await mockAuthApi.logout();
		expect((await mockAuthApi.status()).authenticated).toBe(false);
	});
});

describe('Backups V3 form, cron and YAML helpers', () => {
	it('parses tags, validates control characters and deduplicates', () => {
		expect(parseTags('docs, daily\nprod, docs, ')).toEqual(['docs', 'daily', 'prod']);
		expect(validateTag('nightly')).toBeNull();
		expect(validateTag('bad\u0000')).toContain('control characters');
	});

	it('parses retention numbers explicitly and reports invalid fields', () => {
		expect(parseRetentionNumber('')).toBeNull();
		expect(parseRetentionNumber(' 7 ')).toBe(7);
		expect(parseRetentionNumber('0')).toBe('invalid');
		expect(parseRetentionNumber('-2')).toBe('invalid');
		expect(parseRetentionNumber('abc')).toBe('invalid');

		const parsed = parseRetention({
			keepLast: '3',
			keepDaily: '0',
			keepWeekly: '',
			keepMonthly: '2',
			keepYearly: 'x'
		});
		expect(parsed.policy).toEqual({ keep_last: 3, keep_monthly: 2 });
		expect(parsed.invalidFields).toEqual(['keepDaily', 'keepYearly']);
	});

	it('validates unique names excluding the current record id', () => {
		const backups = [
			{ id: 'b1', name: 'nightly' },
			{ id: 'b2', name: 'weekly' }
		];
		expect(validateBackupName('', backups)).toBe('required');
		expect(validateBackupName('nightly', backups)).toBe('duplicate');
		expect(validateBackupName('nightly', backups, 'b1')).toBeNull();
		expect(validateBackupName('fresh', backups)).toBeNull();
		expect(nameValidationMessage('duplicate', 'nightly', 'en')).toContain('nightly');
		expect(nameValidationMessage('required', '', 'zh-CN')).toContain('不能');
	});

	it('builds a clean draft and detects dirty state', async () => {
		const api = new MockBackupsApi(FIXED_NOW);
		const record = await api.getBackup('b1a2c3d4-1111-4f10-8e2a-1c9d0b44e202');
		const draft = draftFromBackup(record, 'Asia/Shanghai');
		const initial = cloneDraft(draft);
		expect(isDraftDirty(draft, initial)).toBe(false);
		draft.name = 'renamed';
		expect(isDraftDirty(draft, initial)).toBe(true);
		const reset = cloneDraft(initial);
		expect(isDraftDirty(reset, initial)).toBe(false);
		api.reset(FIXED_NOW);
	});

	it('validates drafts and maps schedule-disabled payloads without forcing enabled', () => {
		const base = emptyDraft({ sourceId: 'source-core', repoId: 'repo-restic', timezone: 'UTC' });
		base.name = 'unique';
		base.schedule.cronExpr = '0 3 * * *';
		const valid = validateDraft(base, { backups: [{ id: 'b1', name: 'other' }] });
		expect(valid.valid).toBe(true);
		expect(valid.warningKey).toBe('backups.config.action.ready');

		const duplicate = validateDraft(
			{ ...base, name: 'other' },
			{ backups: [{ id: 'b1', name: 'other' }] }
		);
		expect(duplicate.nameCode).toBe('duplicate');
		expect(duplicate.valid).toBe(false);

		const invalidCron = validateDraft(
			{ ...base, schedule: { ...base.schedule, cronExpr: '@daily' } },
			{ backups: [] }
		);
		expect(invalidCron.valid).toBe(false);
		expect(invalidCron.cronError).toBeTruthy();

		const disabled = { ...base, schedule: { ...base.schedule, enabled: false } };
		expect(validateDraft(disabled, { backups: [] }).valid).toBe(true);
		const payload = draftToWriteInput(disabled);
		expect(payload.schedule.enabled).toBe(false);
	});

	it('seeds new-backup overlap from the system default and preserves existing config overlap', async () => {
		expect(defaultOverlapFromSettings(null)).toBe('skip');
		expect(defaultOverlapFromSettings({ default_overlap: 'queue' })).toBe('queue');
		expect(defaultOverlapFromSettings({ default_overlap: 'unknown' })).toBe('skip');

		const newDraft = emptyDraft({
			sourceId: 'source-core',
			repoId: 'repo-restic',
			timezone: 'UTC',
			overlapPolicy: defaultOverlapFromSettings({ default_overlap: 'queue' })
		});
		newDraft.name = 'new-from-settings';
		newDraft.schedule.cronExpr = '0 3 * * *';
		expect(newDraft.schedule.overlapPolicy).toBe('queue');
		expect(draftToWriteInput(newDraft).schedule.overlap_policy).toBe('queue');
		expect(emptyDraft().schedule.overlapPolicy).toBe('skip');

		const api = new MockBackupsApi(FIXED_NOW);
		const queueRecord = await api.getBackup('b2c3d4e5-2222-4f10-8e2a-1c9d0b44e303');
		const queueDraft = draftFromBackup(queueRecord, 'UTC');
		expect(queueDraft.schedule.overlapPolicy).toBe('queue');
		const queuePayload = draftToWriteInput(queueDraft);
		expect(queuePayload.schedule.overlap_policy).toBe('queue');

		const skipRecord = await api.getBackup('b1a2c3d4-1111-4f10-8e2a-1c9d0b44e202');
		const skipDraft = draftFromBackup(skipRecord, 'UTC');
		expect(skipDraft.schedule.overlapPolicy).toBe('skip');
		const skipPayload = draftToWriteInput(skipDraft);
		expect(skipPayload.schedule.overlap_policy).toBe('skip');
		api.reset(FIXED_NOW);

		expect(backupEditorSource).toContain('getSystemSettings');
		expect(backupEditorSource).toContain('defaultOverlapFromSettings');
	});

	it('summarizes retention in natural language and compact list form', () => {
		expect(retentionNaturalSummary({}, 'en')).toBe('No automatic pruning (keep all snapshots).');
		expect(retentionNaturalSummary({ keep_last: 3 }, 'en')).toBe(
			'Policy: keep only the latest 3 snapshots.'
		);
		expect(retentionNaturalSummary({ keep_daily: 7, keep_weekly: 4 }, 'en')).toContain(
			'7 daily'
		);
		expect(retentionNaturalSummary({ keep_last: 3 }, 'zh-CN')).toContain('3');
		expect(retentionShortSummary({ keep_last: 3 }, 'en')).toBe('Keep last 3');
		expect(retentionShortSummary({ keep_daily: 7, keep_weekly: 4, keep_monthly: 2 }, 'en')).toBe(
			'Keep 7d · 4w · 2m'
		);
		expect(retentionShortSummary({}, 'en')).toBe('No retention');
	});

	it('translates and previews cron expressions in en and zh-CN', () => {
		const enDescription = cronDescription('0 3 * * *', 'en');
		const zhDescription = cronDescription('0 3 * * *', 'zh-CN');
		expect(enDescription).toBeTruthy();
		expect(zhDescription).toBeTruthy();
		expect(zhDescription).not.toBe(enDescription);
		expect(cronDescription('@daily', 'en')).toBeNull();

		const next = cronNextRun('0 3 * * *', 'UTC', new Date('2026-12-22T13:00:00Z'));
		expect(next?.toISOString()).toBe('2026-12-23T03:00:00.000Z');

		const preview = parseCronPreview('0 3 * * *', 'UTC', 'en', new Date('2026-12-22T13:00:00Z'));
		expect(preview.valid).toBe(true);
		expect(preview.nextRun?.toISOString()).toBe('2026-12-23T03:00:00.000Z');

		const invalid = parseCronPreview('99 * * * *', 'UTC', 'en');
		expect(invalid.valid).toBe(false);
		expect(invalid.error).toBeTruthy();

		expect(
			formatScheduleShort(
				{
					enabled: true,
					cron_expr: '0 */4 * * *',
					timezone: 'UTC',
					overlap_policy: 'skip'
				},
				'en'
			)
		).toBe('Every 4h');
		expect(
			formatScheduleShort(
				{
					enabled: true,
					cron_expr: '0 3 * * *',
					timezone: 'UTC',
					overlap_policy: 'skip'
				},
				'en'
			)
		).toBe('Daily 03:00');
		expect(
			formatScheduleShort(
				{
					enabled: false,
					cron_expr: '0 3 * * *',
					timezone: 'UTC',
					overlap_policy: 'skip'
				},
				'en'
			)
		).toBe('Manual only');
		expect(listTimezones()).toContain('UTC');
		expect(listTimezones()).toContain('Asia/Shanghai');
		expect(timezoneOffsetLabel('UTC')).toBeTruthy();
	});

	it('emits canonical YAML omitting empty optional keys and disabled on:', () => {
		const yaml = buildCanonicalYaml({
			name: 'm5-backup',
			repo_name: 'm5-managed-repo',
			source_name: 'm5-source',
			tags: ['m5', 'manual'],
			retention: { keep_last: 3, keep_daily: undefined },
			schedule: {
				enabled: true,
				cron_expr: '0 3 * * *',
				timezone: 'Asia/Shanghai',
				overlap_policy: 'skip'
			}
		});
		expect(yaml).toBe(
			'version: 1\nname: m5-backup\nrepo_name: m5-managed-repo\nsource_name: m5-source\ntags: [m5, manual]\nretention:\n  keep_last: 3\non:\n  cron: "0 3 * * *"\n  timezone: Asia/Shanghai\n  overlap: skip\n'
		);

		const disabled = buildCanonicalYaml({
			name: 'manual-only',
			repo_name: 'repo',
			source_name: 'source',
			tags: [],
			retention: {},
			schedule: {
				enabled: false,
				cron_expr: '0 3 * * *',
				timezone: 'UTC',
				overlap_policy: 'queue'
			}
		});
		expect(disabled).toBe('version: 1\nname: manual-only\nrepo_name: repo\nsource_name: source\n');
		expect(disabled).not.toContain('tags:');
		expect(disabled).not.toContain('retention:');
		expect(disabled).not.toMatch(/^on:/m);
	});

	it('produces the editor YAML from a draft and tokenizes it safely', () => {
		const draft = emptyDraft({
			sourceId: 'source-m5',
			repoId: 'repo-m5',
			timezone: 'Asia/Shanghai'
		});
		draft.name = 'm5-backup';
		draft.tags = ['m5', 'manual'];
		draft.retention.keepLast = '3';
		draft.schedule.cronExpr = '0 3 * * *';
		const yaml = draftToCanonicalYaml(
			draft,
			[{ id: 'source-m5', name: 'm5-source' }],
			[{ id: 'repo-m5', name: 'm5-managed-repo' }]
		);
		expect(yaml).toContain('source_name: m5-source');
		expect(yaml).toContain('repo_name: m5-managed-repo');
		expect(yaml).toContain('cron: "0 3 * * *"');

		const tokens = tokenizeYamlLine('  keep_last: 3');
		expect(tokens.some((token) => token.kind === 'key' && token.text === 'keep_last')).toBe(true);
		expect(tokens.some((token) => token.kind === 'number' && token.text === '3')).toBe(true);
		expect(yamlTokenClass('key')).toContain('text-');
	});

	it('formats bytes, counts, durations and relative timestamps', () => {
		expect(formatBytes(42.8 * 1024 ** 3, 'en')).toBe('42.8 GB');
		expect(formatBytes(0, 'en')).toBe('0 B');
		expect(formatNumber(14208, 'en')).toBe('14,208');
		expect(formatDuration(42_000, 'en')).toBe('42s');
		expect(formatDuration(78_000, 'en')).toBe('1m18s');
		expect(compactDuration(3 * 3600_000 + 41 * 60_000, 'en')).toBe('3h41m');
		expect(
			formatRelativeTime('2026-12-22T16:41:00Z', '2026-12-22T13:00:00Z', 'en')
		).toBe('in 3h41m');
		expect(
			formatRelativeTime('2026-12-22T12:41:00Z', '2026-12-22T13:00:00Z', 'en')
		).toBe('19m ago');
		expect(
			formatRelativeTime('2026-12-22T13:00:00Z', '2026-12-22T13:00:00Z', 'en')
		).toBe('Just now');
		expect(
			formatRelativeTime('2026-12-22T16:41:00Z', '2026-12-22T13:00:00Z', 'zh-CN')
		).toContain('3小时41分');
		expect(formatExactTooltip('2026-12-22T13:00:00Z', 'en')).toContain('UTC');
	});

	it('shares one failed group for Overview and Backup list filtering/counts', () => {
		expect(FAILED_BACKUP_STATUSES).toEqual(['failed', 'canceled', 'interrupted']);
		for (const status of FAILED_BACKUP_STATUSES) {
			expect(isFailedBackupStatus(status)).toBe(true);
			expect(matchesBackupListFilter(status, 'failed')).toBe(true);
		}
		for (const status of ['success', 'warning', 'running', 'paused', 'idle'] as const) {
			expect(isFailedBackupStatus(status)).toBe(false);
			expect(matchesBackupListFilter(status, 'failed')).toBe(false);
		}
		expect(matchesBackupListFilter('warning', 'warning')).toBe(true);
		expect(matchesBackupListFilter('failed', 'all')).toBe(true);
		expect(matchesBackupListFilter('canceled', 'all')).toBe(true);

		const counts = summarizeBackupListStatuses([
			'success',
			'warning',
			'failed',
			'canceled',
			'interrupted',
			'running',
			'paused'
		]);
		expect(counts).toEqual({
			all: 7,
			success: 1,
			warning: 1,
			failed: 3,
			running: 1,
			paused: 1
		});
		expect(counts.success + counts.warning + counts.failed + counts.running + counts.paused).toBe(
			counts.all
		);
	});

	it('resolves global-pause display status without hiding failed runs or GitOps', () => {
		const base = {
			status: 'success' as const,
			managed_by: 'ui',
			schedule: {
				enabled: true,
				cron_expr: '0 3 * * *',
				timezone: 'UTC',
				overlap_policy: 'skip' as const
			}
		};
		expect(resolveBackupDisplayStatus(base, false)).toBe('success');
		expect(resolveBackupDisplayStatus(base, true)).toBe('paused');
		expect(resolveBackupDisplayStatus({ ...base, status: 'failed' }, true)).toBe('failed');
		expect(resolveBackupDisplayStatus({ ...base, status: 'warning' }, true)).toBe('warning');
		expect(resolveBackupDisplayStatus({ ...base, status: 'canceled' }, true)).toBe('canceled');
		expect(resolveBackupDisplayStatus({ ...base, status: 'interrupted' }, true)).toBe('interrupted');
		expect(resolveBackupDisplayStatus({ ...base, status: 'running' }, true)).toBe('running');
		expect(
			resolveBackupDisplayStatus({ ...base, managed_by: 'git:config-sync' }, true)
		).toBe('success');
		expect(
			resolveBackupDisplayStatus(
				{ ...base, schedule: { ...base.schedule, enabled: false } },
				false
			)
		).toBe('paused');
		expect(
			resolveBackupDisplayStatus(
				{ ...base, status: 'failed', schedule: { ...base.schedule, enabled: false } },
				true
			)
		).toBe('failed');

		expect(isPausedForSchedule(base, true)).toBe(true);
		expect(isPausedForSchedule(base, false)).toBe(false);
		expect(isPausedForSchedule({ ...base, managed_by: 'git:config-sync' }, true)).toBe(false);
		
	});

	it('guards ApiError status and message helpers', () => {
		const error = new ApiError('nope', 409);
		expect(error.status).toBe(409);
		expect(error.message).toBe('nope');
	});
});
