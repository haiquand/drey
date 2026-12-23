#!/usr/bin/env node
// Generates multi-resolution M6.1 screenshot evidence against the real compiled
// server + real API-backed SvelteKit bundle. PNGs go to /tmp/m61-screenshots and
// are never committed to the repository.
import { chromium } from '@playwright/test';
import { spawn, execFileSync } from 'node:child_process';
import { once } from 'node:events';
import { promises as fs } from 'node:fs';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';

const ROOT = path.resolve(import.meta.dirname, '..', '..');
const SERVER_BIN = path.join(ROOT, 'bin', 'drey-server');
const OUT_DIR = '/tmp/m61-screenshots';
const MASTER_KEY = '0123456789abcdef'.repeat(4);
const OWNER_USERNAME = 'owner';
const OWNER_PASSWORD = 'Drey-owner-123!';
const REPO_PASSWORD = 'm61-capture-repository-password';

const VIEWPORTS = [
	{ name: '1080p', width: 1920, height: 1080 },
	{ name: '2K', width: 2560, height: 1440 },
	{ name: '4K', width: 3840, height: 2160 }
];
const THEMES = ['light', 'dark'];
const LOCALES = ['en', 'zh-CN'];

async function freePort() {
	const server = net.createServer();
	await new Promise((resolve, reject) => {
		server.once('error', reject);
		server.listen(0, '127.0.0.1', resolve);
	});
	const { port } = server.address();
	await new Promise((resolve) => server.close(resolve));
	return port;
}

function buildEnv(overrides) {
	const env = {};
	for (const [key, value] of Object.entries(process.env)) {
		if (key.startsWith('DREY_') || key.startsWith('RESTIC_') || key.startsWith('SOPS_')) continue;
		env[key] = value;
	}
	return { ...env, ...overrides };
}

async function waitForHealth(baseURL, child) {
	const deadline = Date.now() + 30_000;
	let last = '';
	while (Date.now() < deadline) {
		if (child.exitCode !== null) throw new Error(`drey-server exited early (${child.exitCode})`);
		try {
			const response = await fetch(`${baseURL}/healthz`);
			if (response.ok) return;
			last = `HTTP ${response.status}`;
		} catch (error) {
			last = error instanceof Error ? error.message : String(error);
		}
		await new Promise((resolve) => setTimeout(resolve, 150));
	}
	throw new Error(`timed out waiting for server: ${last}`);
}

async function launchServer(name) {
	try {
		await fs.access(SERVER_BIN);
	} catch {
		throw new Error(`missing ${SERVER_BIN}; run "make build-server" first`);
	}
	const tempDir = await fs.mkdtemp(path.join(os.tmpdir(), `drey-m61-${name}-`));
	const dataDir = path.join(tempDir, 'data');
	const cacheDir = path.join(tempDir, 'restic-cache');
	const port = await freePort();
	const baseURL = `http://127.0.0.1:${port}`;
	const env = buildEnv({
		DREY_DATA_DIR: dataDir,
		DREY_MASTER_KEY: MASTER_KEY,
		DREY_LISTEN: `127.0.0.1:${port}`,
		DREY_RESTIC_PATH: process.env.DREY_RESTIC_PATH || 'restic',
		DREY_BROWSE_ROOTS: tempDir,
		DREY_LOG_LEVEL: 'warn',
		DREY_HOOK_ALLOWED_HOSTS: 'loopback',
		DREY_GITOPS_ALLOW_LOCAL_REPOS: 'true',
		RESTIC_CACHE_DIR: cacheDir
	});
	const child = spawn(SERVER_BIN, [], { env, stdio: ['ignore', 'pipe', 'pipe'] });
	const logs = [];
	child.stdout.on('data', (chunk) => logs.push(String(chunk)));
	child.stderr.on('data', (chunk) => logs.push(String(chunk)));
	const cleanup = async () => {
		if (child.exitCode === null) {
			child.kill('SIGTERM');
			const timeout = setTimeout(() => child.kill('SIGKILL'), 10_000);
			try {
				await once(child, 'exit');
			} catch {
				// ignore
			} finally {
				clearTimeout(timeout);
			}
		}
		await fs.rm(tempDir, { recursive: true, force: true });
	};
	try {
		await waitForHealth(baseURL, child);
	} catch (error) {
		await cleanup();
		throw new Error(`${error instanceof Error ? error.message : String(error)}\n${logs.join('')}`);
	}
	return { baseURL, tempDir, child, logs, cleanup };
}

function captureSessionCookie(response) {
	const getSetCookie = response.headers.getSetCookie;
	const lines =
		typeof getSetCookie === 'function'
			? getSetCookie.call(response.headers)
			: [response.headers.get('set-cookie') || ''];
	for (const line of lines) {
		const match = /(?:^|,)\s*drey_session=([^;,\s]+)/.exec(line);
		if (match) return `drey_session=${match[1]}`;
	}
	return undefined;
}

async function api(server, method, requestPath, body) {
	const headers = {};
	if (server.sessionCookie) headers.Cookie = server.sessionCookie;
	if (body !== undefined) headers['Content-Type'] = 'application/json';
	const response = await fetch(`${server.baseURL}${requestPath}`, {
		method,
		headers,
		body: body === undefined ? undefined : JSON.stringify(body)
	});
	const cookie = captureSessionCookie(response);
	if (cookie) server.sessionCookie = cookie;
	const text = await response.text();
	const data = text ? JSON.parse(text) : undefined;
	if (!response.ok) {
		throw new Error(`${method} ${requestPath} -> ${response.status}: ${text}`);
	}
	return data;
}

async function waitForRun(server, runId) {
	const deadline = Date.now() + 60_000;
	while (Date.now() < deadline) {
		const run = await api(server, 'GET', `/api/v1/runs/${runId}`);
		if (['completed', 'completed_with_warnings', 'failed', 'canceled', 'interrupted'].includes(run.status)) {
			return run;
		}
		await new Promise((resolve) => setTimeout(resolve, 200));
	}
	throw new Error(`timed out waiting for run ${runId}`);
}

async function startAndWaitRun(server, backupId) {
	const queued = await api(server, 'POST', `/api/v1/backups/${backupId}/backup`);
	return waitForRun(server, queued.id);
}

function runGit(cwd, args) {
	return execFileSync('git', args, {
		cwd,
		encoding: 'utf8',
		stdio: ['ignore', 'pipe', 'pipe'],
		env: { ...process.env, GIT_CONFIG_NOSYSTEM: '1', GIT_TERMINAL_PROMPT: '0' }
	}).trim();
}

async function createGitFixture(workRoot, files) {
	const root = path.join(workRoot, 'capture-gitops-fixture');
	const bare = path.join(root, 'repo.git');
	const work = path.join(root, 'work');
	await fs.mkdir(root, { recursive: true });
	runGit(root, ['init', '--bare', '-b', 'main', bare]);
	runGit(root, ['init', '-b', 'main', work]);
	runGit(work, ['config', 'user.email', 'capture@example.test']);
	runGit(work, ['config', 'user.name', 'Drey Capture']);
	runGit(work, ['config', 'commit.gpgsign', 'false']);
	runGit(work, ['remote', 'add', 'origin', bare]);
	for (const [relPath, content] of Object.entries(files)) {
		const fullPath = path.join(work, relPath);
		await fs.mkdir(path.dirname(fullPath), { recursive: true });
		await fs.writeFile(fullPath, content, 'utf8');
	}
	runGit(work, ['add', '-A']);
	runGit(work, ['commit', '--allow-empty', '-m', 'capture bundle']);
	runGit(work, ['push', 'origin', 'main']);
	return { bare, commit: runGit(work, ['rev-parse', 'HEAD']) };
}

async function seedMainServer(server) {
	// Owner account so the app login flow uses the real cookie session.
	await api(server, 'POST', '/api/v1/auth/setup', {
		username: OWNER_USERNAME,
		password: OWNER_PASSWORD
	});

	const repoDir = path.join(server.tempDir, 'restic-home');
	const repo = await api(server, 'POST', '/api/v1/repos', {
		name: 'restic-rest-server',
		type: 'local',
		location: repoDir,
		origin: 'init',
		password: REPO_PASSWORD
	});
	const coreDir = path.join(server.tempDir, 'source-core');
	await fs.mkdir(path.join(coreDir, 'nested'), { recursive: true });
	await fs.writeFile(path.join(coreDir, 'design-spec-v3.md'), '# Drey M6.1\n');
	await fs.writeFile(path.join(coreDir, 'nested', 'notes.txt'), 'capture payload\n');
	const coreSource = await api(server, 'POST', '/api/v1/sources', {
		name: 'Core',
		paths: [coreDir]
	});
	const home = await api(server, 'POST', '/api/v1/backups', {
		name: 'home-documents',
		repo_id: repo.id,
		source_id: coreSource.id,
		tags: ['docs', 'daily'],
		retention: { keep_daily: 7, keep_weekly: 4, keep_monthly: 2 },
		schedule: {
			enabled: true,
			cron_expr: '0 */4 * * *',
			timezone: 'Asia/Shanghai',
			overlap_policy: 'skip'
		}
	});
	const project = await api(server, 'POST', '/api/v1/backups', {
		name: 'project-workspaces',
		repo_id: repo.id,
		source_id: coreSource.id,
		tags: ['code'],
		retention: { keep_last: 24, keep_daily: 7 },
		schedule: {
			enabled: true,
			cron_expr: '0 * * * *',
			timezone: 'Asia/Shanghai',
			overlap_policy: 'queue'
		}
	});
	await startAndWaitRun(server, home.id);
	await new Promise((resolve) => setTimeout(resolve, 1100));
	await startAndWaitRun(server, project.id);

	// A failed run so the Backups list shows the rose left accent + error copy.
	const mediaDir = path.join(server.tempDir, 'source-media');
	await fs.mkdir(mediaDir, { recursive: true });
	await fs.writeFile(path.join(mediaDir, 'photo.jpg'), 'media payload\n');
	const mediaSource = await api(server, 'POST', '/api/v1/sources', {
		name: 'Media',
		paths: [mediaDir]
	});
	const media = await api(server, 'POST', '/api/v1/backups', {
		name: 'media-library',
		repo_id: repo.id,
		source_id: mediaSource.id,
		tags: ['media', 'photos'],
		retention: { keep_daily: 7, keep_weekly: 4, keep_monthly: 6, keep_yearly: 1 },
		schedule: {
			enabled: true,
			cron_expr: '0 2 * * *',
			timezone: 'Asia/Shanghai',
			overlap_policy: 'skip'
		}
	});
	await fs.rm(mediaDir, { recursive: true, force: true });
	const failedRun = await startAndWaitRun(server, media.id);
	if (failedRun.status !== 'failed') {
		throw new Error(`expected media backup to fail, got ${failedRun.status}`);
	}

	// A GitOps-managed backup created through the real sync plan/apply API.
	const gitRepoDir = path.join(server.tempDir, 'restic-m5');
	const gitSourceDir = path.join(server.tempDir, 'source-m5');
	await fs.mkdir(gitSourceDir, { recursive: true });
	await fs.writeFile(path.join(gitSourceDir, 'manual.txt'), 'gitops capture payload\n');
	const bundle = `version: 1
repositories:
  - name: m5-managed-repo
    type: local
    location: ${JSON.stringify(gitRepoDir)}
    password: ${JSON.stringify(REPO_PASSWORD)}
sources:
  - name: m5-source
    paths:
      - ${JSON.stringify(gitSourceDir)}
backups:
  - name: m5-backup
    repo_name: m5-managed-repo
    source_name: m5-source
    tags:
      - m5
      - manual
    retention:
      keep_last: 3
    on:
      cron: "0 3 * * *"
      timezone: Asia/Shanghai
      overlap: skip
`;
	const fixture = await createGitFixture(server.tempDir, { 'bundle/bundle.yaml': bundle });
	const sync = await api(server, 'POST', '/api/v1/syncs', {
		name: 'config-sync',
		repo_url: fixture.bare,
		branch: 'main',
		scan_paths: ['bundle'],
		auth_type: 'none'
	});
	const plan = await api(server, 'POST', `/api/v1/syncs/${sync.id}/plan`);
	await api(server, 'POST', `/api/v1/syncs/${sync.id}/apply`, {
		expected_commit_sha: plan.commit_sha
	});
	const backups = await api(server, 'GET', '/api/v1/backups');
	const gitBackup = backups.backups.find((item) => item.name === 'm5-backup');
	if (!gitBackup) throw new Error('gitops backup was not created');
	await startAndWaitRun(server, gitBackup.id);

	return { homeId: home.id, gitId: gitBackup.id };
}

function addInitScript({ theme, locale }) {
	return `try {
		localStorage.setItem('drey.theme', ${JSON.stringify(theme)});
		localStorage.setItem('drey.locale', ${JSON.stringify(locale)});
	} catch (_) {}`;
}

async function importCompleted(context, page, filename) {
	await page.screenshot({ path: path.join(OUT_DIR, filename), fullPage: false });
	await context.close();
}

async function main() {
	await fs.rm(OUT_DIR, { recursive: true, force: true });
	await fs.mkdir(OUT_DIR, { recursive: true });
	const manifest = [];
	const checks = [];
	const browser = await chromium.launch();

	const authServer = await launchServer('auth');
	const mainServer = await launchServer('main');
	try {
		const seeded = await seedMainServer(mainServer);

		for (const viewport of VIEWPORTS) {
			for (const theme of THEMES) {
				for (const locale of LOCALES) {
					const suffix = `${viewport.name}__${theme}__${locale}.png`;

					// /setup on a genuinely uninitialized server (no sidebar).
					{
						const context = await browser.newContext({
							viewport: { width: viewport.width, height: viewport.height }
						});
						await context.addInitScript(addInitScript({ theme, locale }));
						const page = await context.newPage();
						await page.goto(`${authServer.baseURL}/setup`);
						await page.getByRole('heading', { level: 1 }).waitFor();
						const sidebarCount = await page.locator('[data-slot="sidebar"]').count();
						if (sidebarCount !== 0) checks.push(`FAIL setup sidebar present ${suffix}`);
						const filename = `setup__${suffix}`;
						await page.screenshot({ path: path.join(OUT_DIR, filename) });
						manifest.push({
							file: filename,
							viewport: `${viewport.width}x${viewport.height}`,
							theme,
							locale,
							state: '/setup',
							demonstrates: 'Full-viewport initial owner setup card, language/theme pills, strength bar; no sidebar.'
						});
						await context.close();
					}

					const context = await browser.newContext({
						viewport: { width: viewport.width, height: viewport.height }
					});
					await context.addInitScript(addInitScript({ theme, locale }));
					const page = await context.newPage();

					// /login on initialized server, fresh anonymous context.
					await page.goto(`${mainServer.baseURL}/login`);
					await page.getByRole('heading', { name: /Sign in to Drey|登录 Drey/ }).waitFor();
					const loginSidebar = await page.locator('[data-slot="sidebar"]').count();
					if (loginSidebar !== 0) checks.push(`FAIL login sidebar present ${suffix}`);
					{
						const filename = `login__${suffix}`;
						await page.screenshot({ path: path.join(OUT_DIR, filename) });
						manifest.push({
							file: filename,
							viewport: `${viewport.width}x${viewport.height}`,
							theme,
							locale,
							state: '/login',
							demonstrates: 'Minimal owner login card on full-viewport canvas, language/theme pills, no signup link.'
						});
					}

					await page.locator('#login-username').fill(OWNER_USERNAME);
					await page.locator('#login-password').fill(OWNER_PASSWORD);
					await page.getByRole('button', { name: /Sign in|登录/ }).click();
					await page.getByRole('heading', { name: /Overview|概览/ }).waitFor();

					// Backups list with global paused banner + top-center full-viewport toast.
					await api(mainServer, 'POST', '/api/v1/backups/resume-all');
					await page.goto(`${mainServer.baseURL}/backups`);
					await page.getByRole('heading', { name: /Backups|备份/ }).waitFor();
					await page.getByRole('link', { name: 'home-documents', exact: true }).waitFor();
					await page.getByRole('button', { name: /^Pause all$|^全部暂停$/ }).first().click();
					const dialog = page.locator('[data-slot="alert-dialog-content"]');
					await dialog.waitFor();
					await dialog.getByRole('button', { name: /^Pause all$|^全部暂停$/ }).click();
					await dialog.waitFor({ state: 'hidden' });
					await page.locator('[data-sonner-toast]').first().waitFor();
					const bannerVisible = await page
						.getByText(/Global scheduling paused|全局调度已暂停/)
						.isVisible();
					const toastBox = await page.locator('[data-sonner-toast]').first().boundingBox();
					const toastCenter = toastBox ? toastBox.x + toastBox.width / 2 : -1;
					const expectedCenter = viewport.width / 2;
					if (!bannerVisible) checks.push(`FAIL paused banner missing ${suffix}`);
					if (!toastBox || Math.abs(toastCenter - expectedCenter) > 4) {
						checks.push(
							`FAIL toast not centered ${suffix}: center=${toastCenter.toFixed(1)} expected=${expectedCenter}`
						);
					}
					const sidebarBox = await page.locator('[data-slot="sidebar"]').first().boundingBox();
					const sidebarText = await page.locator('[data-slot="sidebar"]').first().innerText();
					if (sidebarBox && Math.abs(sidebarBox.width - 240) > 2) {
						checks.push(`FAIL sidebar width ${suffix}: ${sidebarBox.width}`);
					}
					if (/v\d+\.\d+\.\d+/.test(sidebarText)) {
						checks.push(`FAIL sidebar shows version ${suffix}`);
					}
					{
						const filename = `backups-list__${suffix}`;
						await page.screenshot({ path: path.join(OUT_DIR, filename) });
						manifest.push({
							file: filename,
							viewport: `${viewport.width}x${viewport.height}`,
							theme,
							locale,
							state: '/backups (globally paused + toast)',
							demonstrates: `6-column Backups table, failed row rose accent, GitOps YAML lock, amber paused banner, full-viewport centered toast (center x=${toastCenter.toFixed(1)} / ${expectedCenter}).`
						});
					}
					await page
						.locator('[data-sonner-toast]')
						.getByRole('button', { name: /^Undo$|^撤销$/ })
						.click()
						.catch(() => undefined);
					await api(mainServer, 'POST', '/api/v1/backups/resume-all');

					// Backup detail page.
					await page.goto(`${mainServer.baseURL}/backups/${seeded.homeId}`);
					await page.getByRole('heading', { name: 'home-documents', level: 1 }).waitFor();
					await page.locator('div.max-h-80').waitFor();
					const detailText = await page.locator('body').innerText();
					if (detailText.includes(seeded.homeId)) {
						checks.push(`FAIL backup detail renders internal id ${suffix}`);
					}
					const hasHeartbeat = await page.getByText(/heartbeat/i).count();
					if (hasHeartbeat > 0) checks.push(`FAIL backup detail heartbeat ${suffix}`);
					{
						const filename = `backup-detail__${suffix}`;
						await page.screenshot({ path: path.join(OUT_DIR, filename) });
						manifest.push({
							file: filename,
							viewport: `${viewport.width}x${viewport.height}`,
							theme,
							locale,
							state: '/backups/[id]',
							demonstrates: 'Breadcrumb (no UUID), latest-run 3-card summary, config strip, persisted log, recent snapshots.'
						});
					}

					// New Backup form (always-visible floating action bar + 390px YAML preview).
					await page.goto(`${mainServer.baseURL}/backups/new`);
					await page.getByRole('heading', { name: /New backup|新建备份/ }).waitFor();
					await page.locator('#backup-name').fill('new-nightly');
					await page.locator('#backup-cron').fill('0 3 * * *');
					const newYamlBox = await page.locator('[aria-readonly="true"]').boundingBox();
					const newNameBox = await page.locator('#backup-name').boundingBox();
					if (viewport.name === '4K') {
						if (!newYamlBox || Math.abs(newYamlBox.width - 390) > 2) {
							checks.push(`FAIL 4K new YAML width ${suffix}: ${newYamlBox?.width}`);
						}
						if (!newYamlBox || !newNameBox || newYamlBox.x <= newNameBox.x) {
							checks.push(`FAIL 4K new split columns ${suffix}`);
						}
						const containerBox = await page.locator('.max-w-\\[1360px\\]').first().boundingBox();
						if (containerBox && containerBox.width > 1362) {
							checks.push(`FAIL 4K workspace too wide ${suffix}: ${containerBox.width}`);
						}
					}
					{
						const filename = `backup-new__${suffix}`;
						await page.screenshot({ path: path.join(OUT_DIR, filename) });
						manifest.push({
							file: filename,
							viewport: `${viewport.width}x${viewport.height}`,
							theme,
							locale,
							state: '/backups/new',
							demonstrates: 'New Backup form with basics, cron preview, retention summary, read-only live YAML preview and floating Create bar.'
						});
					}

					// Backup Config form.
					await page.goto(`${mainServer.baseURL}/backups/${seeded.homeId}/config`);
					await page.getByRole('heading', { level: 1 }).waitFor();
					const configYamlBox = await page.locator('[aria-readonly="true"]').boundingBox();
					if (viewport.name === '4K' && (!configYamlBox || Math.abs(configYamlBox.width - 390) > 2)) {
						checks.push(`FAIL 4K config YAML width ${suffix}: ${configYamlBox?.width}`);
					}
					{
						const filename = `backup-config__${suffix}`;
						await page.screenshot({ path: path.join(OUT_DIR, filename) });
						manifest.push({
							file: filename,
							viewport: `${viewport.width}x${viewport.height}`,
							theme,
							locale,
							state: '/backups/[id]/config',
							demonstrates: 'Config editor at 4K-safe split layout with sticky 390px read-only YAML preview; clean state hides floating bar.'
						});
					}

					if (viewport.name === '4K') {
						// Dirty config + beforeNavigate AlertDialog.
						await page.locator('#backup-name').fill('home-documents-edited');
						await page.getByText(/Unsaved changes|未保存/).first().waitFor();
						await page.getByRole('link', { name: /Backups|备份/, exact: true }).first().click();
						const alert = page.locator('[data-slot="alert-dialog-content"]');
						await alert.waitFor();
						{
							const filename = `backup-config-unsaved-dialog__${suffix}`;
							await page.screenshot({ path: path.join(OUT_DIR, filename) });
							manifest.push({
								file: filename,
								viewport: `${viewport.width}x${viewport.height}`,
								theme,
								locale,
								state: '/backups/[id]/config dirty beforeNavigate AlertDialog',
								demonstrates: 'Dirty config floating bar + rounded-3xl unsaved changes AlertDialog.'
							});
						}
						await alert.getByRole('button', { name: /Keep editing|继续编辑/ }).click();
						await alert.waitFor({ state: 'hidden' });
						await page.getByRole('button', { name: /Discard changes|放弃更改/ }).click();

						// Delete name-confirmation dialog.
						await page.getByRole('button', { name: /Delete backup|删除备份/ }).click();
						await alert.waitFor();
						await alert.locator('#delete-confirm-input').fill('home');
						{
							const filename = `backup-delete-confirm__${suffix}`;
							await page.screenshot({ path: path.join(OUT_DIR, filename) });
							manifest.push({
								file: filename,
								viewport: `${viewport.width}x${viewport.height}`,
								theme,
								locale,
								state: '/backups/[id]/config delete confirmation',
								demonstrates: 'GitHub-style exact-name delete confirmation dialog with disabled confirm until the name matches.'
							});
						}
						await alert.getByRole('button', { name: /Cancel|取消/ }).click();
						await alert.waitFor({ state: 'hidden' });

						// New Backup dirty AlertDialog.
						await page.goto(`${mainServer.baseURL}/backups/new`);
						await page.getByRole('heading', { name: /New backup|新建备份/ }).waitFor();
						await page.locator('#backup-name').fill('unsaved-new-backup');
						await page.getByRole('link', { name: /Backups|备份/, exact: true }).first().click();
						await alert.waitFor();
						{
							const filename = `backup-new-unsaved-dialog__${suffix}`;
							await page.screenshot({ path: path.join(OUT_DIR, filename) });
							manifest.push({
								file: filename,
								viewport: `${viewport.width}x${viewport.height}`,
								theme,
								locale,
								state: '/backups/new dirty beforeNavigate AlertDialog',
								demonstrates: 'New Backup dirty state intercepted by beforeNavigate AlertDialog.'
							});
						}
						await alert.getByRole('button', { name: /Keep editing|继续编辑/ }).click();
						await alert.waitFor({ state: 'hidden' });

						// GitOps read-only config state.
						await page.goto(`${mainServer.baseURL}/backups/${seeded.gitId}/config`);
						await page
							.getByText(/Managed by external YAML file|由外部 YAML 文件/)
							.waitFor();
						{
							const filename = `backup-config-gitops__${suffix}`;
							await page.screenshot({ path: path.join(OUT_DIR, filename) });
							manifest.push({
								file: filename,
								viewport: `${viewport.width}x${viewport.height}`,
								theme,
								locale,
								state: '/backups/[id]/config GitOps read-only',
								demonstrates: 'GitOps read-only banner/badge, disabled fields, no Save/Delete, read-only YAML copy available.'
							});
						}
					}

					await context.close();
				}
			}
		}
	} finally {
		await authServer.cleanup();
		await mainServer.cleanup();
		await browser.close();
	}

	const manifestLines = [
		'# M6.1 screenshot manifest',
		'',
		`Captured against real \`bin/drey-server\` + built Web UI (real API/cookie session, real restic/GitOps data).`,
		`Viewports: ${VIEWPORTS.map((v) => `${v.name}=${v.width}x${v.height}`).join(', ')}; themes: ${THEMES.join('/')}; locales: ${LOCALES.join('/')}.`,
		`Screenshots: ${manifest.length}`,
		'',
		'| File | Viewport | Theme | Locale | State | Demonstrates |',
		'| --- | --- | --- | --- | --- | --- |'
	];
	for (const entry of manifest) {
		manifestLines.push(
			`| \`${entry.file}\` | ${entry.viewport} | ${entry.theme} | ${entry.locale} | ${entry.state} | ${entry.demonstrates.replace(/\|/g, '\\|')} |`
		);
	}
	manifestLines.push('', '## Automated visual/Do-Not checks', '');
	if (checks.length === 0) {
		manifestLines.push(
			'- PASS: toast centered on full 100vw (within 4px), amber paused banner visible.',
			'- PASS: sidebar is 240px, has no version string, and auth pages render without sidebar.',
			'- PASS: 4K New/Config use max-w-[1360px] split with a 390px YAML column.',
			'- PASS: backup detail renders no internal database ID and no 10-run heartbeat bar.'
		);
	} else {
		for (const check of checks) manifestLines.push(`- ${check}`);
	}
	await fs.writeFile(path.join(OUT_DIR, 'manifest.md'), manifestLines.join('\n') + '\n', 'utf8');
	console.log(`Captured ${manifest.length} screenshots to ${OUT_DIR}`);
	console.log(`Manifest: ${path.join(OUT_DIR, 'manifest.md')}`);
	if (checks.length > 0) {
		console.error(checks.join('\n'));
		process.exitCode = 1;
	}
}

main().catch((error) => {
	console.error(error);
	process.exitCode = 1;
});
