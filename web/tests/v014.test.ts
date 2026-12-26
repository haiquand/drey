import { describe, expect, it } from 'vitest';
import {
	draftFromBackup,
	draftToCanonicalYaml,
	draftToWriteInput,
	emptyDraft,
	hasPatternListError,
	isDraftDirty,
	parseLineList,
	parseNonNegativeInt,
	parseReadConcurrency,
	validateDraft,
	validateExcludeLargerThan
} from '../src/lib/backups/v3/form';
import type { BackupRecord } from '../src/lib/backups/v3/model';
import {
	copiedSnapshotsCount,
	extractJobSteps,
	isContinueOnAlways,
	stepCopySummary
} from '../src/lib/jobs/flow';
import {
	emptyRepositoryDraft,
	repositoryToCanonicalYaml,
	toCreateRepositoryRequest
} from '../src/lib/repositories/flow';
import {
	activityOperationKind,
	activityRunDestination,
	activityRunKindLabelKey
} from '../src/lib/runs/activity';

describe('v0.1.4 backups advanced exclusions and runtime options', () => {
	it('parses and validates restic sizes, limits, read_concurrency, and pattern lists', () => {
		expect(parseLineList('*.tmp\n\n  *.log  \r\n')).toEqual(['*.tmp', '*.log']);
		expect(hasPatternListError('*.tmp\n.nobackup')).toBe(false);
		expect(hasPatternListError('../escape')).toBe(true);
		expect(hasPatternListError('bad\u0000entry')).toBe(true);

		expect(validateExcludeLargerThan('')).toBe(true);
		expect(validateExcludeLargerThan('100M')).toBe(true);
		expect(validateExcludeLargerThan('2G')).toBe(true);
		expect(validateExcludeLargerThan('1T')).toBe(true);
		expect(validateExcludeLargerThan('512B')).toBe(true);
		expect(validateExcludeLargerThan('10m')).toBe(true);
		expect(validateExcludeLargerThan('50k')).toBe(true);
		expect(validateExcludeLargerThan('1024')).toBe(true);
		expect(validateExcludeLargerThan('1024b')).toBe(true);
		expect(validateExcludeLargerThan('256KiB')).toBe(false);
		expect(validateExcludeLargerThan('10MiB')).toBe(false);
		expect(validateExcludeLargerThan('2GiB')).toBe(false);
		expect(validateExcludeLargerThan('1TiB')).toBe(false);
		expect(validateExcludeLargerThan('1KB')).toBe(false);
		expect(validateExcludeLargerThan('0x10')).toBe(false);
		expect(validateExcludeLargerThan('1.5G')).toBe(false);
		expect(validateExcludeLargerThan('abc')).toBe(false);
		expect(validateExcludeLargerThan('-10M')).toBe(false);

		expect(parseNonNegativeInt('')).toBe(0);
		expect(parseNonNegativeInt('0')).toBe(0);
		expect(parseNonNegativeInt('1024')).toBe(1024);
		expect(parseNonNegativeInt(512)).toBe(512);
		expect(parseNonNegativeInt(null)).toBe(0);
		expect(parseNonNegativeInt('-1')).toBe('invalid');
		expect(parseNonNegativeInt('12.5')).toBe('invalid');

		expect(parseReadConcurrency('')).toBe(0);
		expect(parseReadConcurrency('0')).toBe(0);
		expect(parseReadConcurrency('1')).toBe(1);
		expect(parseReadConcurrency('32')).toBe(32);
		expect(parseReadConcurrency('33')).toBe('invalid');
		expect(parseReadConcurrency('-1')).toBe('invalid');
	});

	it('round-trips all v0.1.4 fields between BackupRecord, draft, write payload, and YAML', () => {
		const record: BackupRecord = {
			id: 'b-1',
			name: 'photos',
			source_id: 's-1',
			source_name: 'nas-photos',
			repo_id: 'r-1',
			repo_name: 'primary',
			managed_by: 'ui',
			tags: ['media'],
			excludes: ['*.tmp'],
			iexcludes: ['*.JPG'],
			exclude_files: ['/etc/drey/excl.txt'],
			exclude_caches: true,
			exclude_if_present: ['.nobackup'],
			exclude_larger_than: '500M',
			one_file_system: true,
			host: 'nas-01',
			compression: 'off',
			skip_if_unchanged: true,
			limit_upload: 2048,
			limit_download: 4096,
			read_concurrency: 6,
			retention: { keep_last: 7 },
			schedule: { enabled: false, cron_expr: '', timezone: 'UTC', overlap_policy: 'skip' },
			status: 'success',
			snapshots: [],
			runs: []
		};

		const draft = draftFromBackup(record, 'UTC');
		const input = draftToWriteInput(draft);
		expect(input.excludes).toEqual(['*.tmp']);
		expect(input.iexcludes).toEqual(['*.JPG']);
		expect(input.exclude_files).toEqual(['/etc/drey/excl.txt']);
		expect(input.exclude_caches).toBe(true);
		expect(input.exclude_if_present).toEqual(['.nobackup']);
		expect(input.exclude_larger_than).toBe('500M');
		expect(input.one_file_system).toBe(true);
		expect(input.host).toBe('nas-01');
		expect(input.compression).toBe('off');
		expect(input.skip_if_unchanged).toBe(true);
		expect(input.limit_upload).toBe(2048);
		expect(input.limit_download).toBe(4096);
		expect(input.read_concurrency).toBe(6);

		const yaml = draftToCanonicalYaml(
			draft,
			[{ id: 's-1', name: 'nas-photos' }],
			[{ id: 'r-1', name: 'primary' }]
		);
		for (const fragment of [
			'iexcludes:',
			'exclude_files:',
			'exclude_caches: true',
			'exclude_if_present:',
			'exclude_larger_than: 500M',
			'one_file_system: true',
			'host: nas-01',
			'compression: off',
			'skip_if_unchanged: true',
			'limit_upload: 2048',
			'limit_download: 4096',
			'read_concurrency: 6'
		]) {
			expect(yaml).toContain(fragment);
		}

		// Editing an advanced option marks draft dirty.
		const modified = { ...draft, skipIfUnchanged: false };
		expect(isDraftDirty(modified, draft)).toBe(true);
	});

	it('blocks submission on invalid advanced options', () => {
		const draft = emptyDraft({ sourceId: 's-1', repoId: 'r-1' });
		draft.name = 'valid-name';
		draft.schedule.enabled = false;
		draft.excludeLargerThan = 'invalid-size';
		draft.readConcurrency = '33';
		draft.limitUpload = '-5';
		draft.iexcludesText = '../escape';
		const result = validateDraft(draft, { backups: [] });
		expect(result.valid).toBe(false);
		expect(result.excludeLargerThanInvalid).toBe(true);
		expect(result.readConcurrencyInvalid).toBe(true);
		expect(result.limitUploadInvalid).toBe(true);
		expect(result.iexcludesInvalid).toBe(true);
		expect(result.warningKey).toBe('backups.config.action.invalidOptions');
	});
});

describe('v0.1.4 jobs copy step and continue_on: always', () => {
	it('extracts copy step metadata, continue_on always flag, and copied_snapshots count', () => {
		const steps = extractJobSteps({
			definition: {
				steps: [
					{ id: 'mount', uses: 'http', with: { url: 'http://127.0.0.1:9000/mount' } },
					{
						id: 'copy',
						uses: 'copy',
						needs: ['mount'],
						with: { from_repo: 'primary', to_repo: 'cold' }
					},
					{
						id: 'unmount',
						uses: 'http',
						needs: ['copy'],
						continue_on: 'always',
						with: { url: 'http://127.0.0.1:9000/unmount' }
					}
				]
			}
		});
		expect(steps).toHaveLength(3);
		expect(stepCopySummary(steps[1])).toBe('primary → cold');
		expect(
			stepCopySummary(
				{ action: 'copy', params: { from_repo_id: 'id-1', to_repo_id: 'id-2' } },
				{ 'id-1': 'primary', 'id-2': 'cold' }
			)
		).toBe('primary → cold');
		expect(isContinueOnAlways(steps[1])).toBe(false);
		expect(steps[2].continueOn).toBe('always');
		expect(isContinueOnAlways(steps[2])).toBe(true);
		expect(copiedSnapshotsCount({ copied_snapshots: 3 })).toBe(3);
		expect(copiedSnapshotsCount({ copied_snapshots: 0 })).toBe(0);
		expect(copiedSnapshotsCount({})).toBeNull();
	});
});

describe('v0.1.4 repositories chunker params and activity copy kind', () => {
	it('includes copy_chunker_params_from only for init origin', () => {
		const initDraft = {
			...emptyRepositoryDraft(),
			name: 'cold',
			origin: 'init' as const,
			location: '/srv/cold',
			password: 'pw',
			copyChunkerParamsFrom: 'primary'
		};
		expect(toCreateRepositoryRequest(initDraft).copy_chunker_params_from).toBe('primary');
		expect(repositoryToCanonicalYaml(initDraft)).toContain('copy_chunker_params_from: primary');

		const attachDraft = { ...initDraft, origin: 'attach' as const };
		expect(toCreateRepositoryRequest(attachDraft).copy_chunker_params_from).toBeUndefined();
	});

	it('maps copy operation kind and destination in Activity', () => {
		expect(activityOperationKind('copy')).toBe('copy');
		expect(activityRunKindLabelKey('copy')).toBe('activity.runs.kind.copy');
		expect(
			activityRunDestination({
				id: 'run-1',
				kind: 'copy',
				operation: 'copy',
				target_type: 'repository',
				target_id: 'repo-42',
				target_name: 'cold',
				backup_id: null,
				job_id: null,
				run_number: null,
				status: 'completed',
				error: '',
				started_at: '2026-12-27T00:00:00Z',
				finished_at: '2026-12-27T00:00:05Z',
				cancelable: false,
				has_log: true,
				step_operations: [],
				steps_count: 0
			})
		).toBe('/repositories/repo-42');
	});
});
