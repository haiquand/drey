import { describe, expect, it } from 'vitest';
import { en } from '../src/lib/i18n/en';
import { zhCN } from '../src/lib/i18n/zh-CN';
import { dictionaries, interpolate, translate, type Locale } from '../src/lib/i18n/index.svelte';

describe('i18n dictionaries', () => {
	it('keeps en and zh-CN keys in exact symmetry', () => {
		const enKeys = Object.keys(en).sort();
		const zhKeys = Object.keys(zhCN).sort();
		expect(zhKeys).toEqual(enKeys);
		expect(Object.keys(dictionaries.en).sort()).toEqual(enKeys);
		expect(Object.keys(dictionaries['zh-CN']).sort()).toEqual(enKeys);
	});

	it('has no empty strings and no banned "Backup jobs" terminology', () => {
		for (const locale of ['en', 'zh-CN'] as const) {
			const dictionary = dictionaries[locale] as Record<string, string>;
			for (const [key, value] of Object.entries(dictionary)) {
				expect(value.trim().length, `${locale}:${key}`).toBeGreaterThan(0);
			}
			for (const value of Object.values(dictionary)) {
				expect(value.toLowerCase()).not.toContain('backup jobs');
				expect(value).not.toContain('备份任务');
			}
		}
	});

	it('uses accurate no-plan and real audit trigger wording', () => {
		expect(translate('en', 'overview.kpi.noPlanYet')).toBe('No scheduled runs');
		expect(translate('zh-CN', 'overview.kpi.noPlanYet')).toBe('暂无计划运行');
		expect(translate('en', 'activity.audit.trigger.poll')).toBe('Poll');
		expect(translate('zh-CN', 'activity.audit.trigger.poll')).toBe('轮询');
		expect(translate('en', 'activity.audit.trigger.system')).toBe('System');
		expect(translate('zh-CN', 'activity.audit.trigger.system')).toBe('系统');
		expect(translate('en', 'overview.banner.failed.titleOne', { n: 1 })).toBe(
			'1 backup failed recently'
		);
		expect(translate('en', 'overview.banner.failed.titleMany', { n: 2 })).toBe(
			'2 backups failed recently'
		);
		expect(translate('zh-CN', 'overview.banner.failed.titleOne', { n: 1 })).toBe(
			'最近有 1 个备份失败'
		);
		expect(translate('zh-CN', 'overview.banner.failed.titleMany', { n: 2 })).toBe(
			'最近有 2 个备份失败'
		);
	});

	it('interpolates named parameters and keeps unknown placeholders untouched', () => {
		expect(interpolate('Paused {n} backups · {missing}', { n: 4 })).toBe(
			'Paused 4 backups · {missing}'
		);
		expect(interpolate('plain')).toBe('plain');
	});

	it('translates both locales including parameterized strings', () => {
		expect(translate('en', 'backups.list.title')).toBe('Backups');
		expect(translate('zh-CN', 'backups.list.title')).toBe('备份');
		expect(translate('en', 'backups.config.name.duplicate', { name: 'home' })).toContain('home');
		expect(translate('zh-CN', 'backups.config.name.duplicate', { name: 'home' })).toContain(
			'home'
		);
		expect(translate('en', 'auth.login.title')).toBe('Sign in to Drey');
		expect(translate('zh-CN', 'auth.setup.cta')).toBe('创建账号并进入');
	});

	it('falls back to English when a key is requested for an unexpected locale value', () => {
		expect(translate('fr' as Locale, 'nav.backups')).toBe('Backups');
	});
});
