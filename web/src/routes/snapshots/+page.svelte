<script lang="ts">
	import { onMount } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Card from '$lib/components/Card.svelte';
	import { getStoredToken } from '$lib/api/token';
	import { cn } from '$lib/utils';
	import {
		actionErrorMessage,
		listRepositories,
		listSnapshotTree,
		listSnapshots,
		restoreFeedback,
		unlockFeedback,
		unlockRepository,
		type Repository,
		type Run,
		type Snapshot,
		type TreeNode
	} from '$lib/snapshots/actions';
	import {
		downloadSnapshotFile,
		triggerAnchorDownload,
		SnapshotDownloadError,
		type DownloadDeps
	} from '$lib/snapshots/download';
	import {
		filterTreeNodes,
		formatBytes,
		formatSnapshotTime,
		isDirectoryNode,
		joinSnapshotPath,
		parentSnapshotPath,
		shortSnapshotId,
		snapshotBreadcrumbs,
		type Breadcrumb
	} from '$lib/snapshots/paths';
	import RestoreDialog from './RestoreDialog.svelte';

	let repositories = $state<Repository[]>([]);
	let repoID = $state('');
	let snapshots = $state<Snapshot[]>([]);
	let snapshotsLoading = $state(false);
	let snapshotsError = $state<string | null>(null);

	let selectedID = $state<string | null>(null);
	let treePath = $state('/');
	let nodes = $state<TreeNode[]>([]);
	let treeLoading = $state(false);
	let treeError = $state<string | null>(null);

	let downloading = $state<string | null>(null);
	let unlockBusy = $state(false);
	let actionError = $state<string | null>(null);
	let notice = $state<string | null>(null);

	let restoreOpen = $state(false);
	let restoreSnapshot = $state<Snapshot | null>(null);

	const selected = $derived(snapshots.find((snapshot) => snapshot.id === selectedID) ?? null);
	const breadcrumbs = $derived.by((): Breadcrumb[] => {
		try {
			return snapshotBreadcrumbs(treePath);
		} catch {
			return [{ label: 'Snapshot root', path: '/' }];
		}
	});

	const downloadDeps: DownloadDeps = {
		fetch: (input, init) => fetch(input, init),
		createObjectURL: (blob) => URL.createObjectURL(blob),
		revokeObjectURL: (url) => URL.revokeObjectURL(url),
		triggerDownload: triggerAnchorDownload,
		baseUrl: import.meta.env?.VITE_API_BASE_URL ?? ''
	};

	onMount(async () => {
		await loadRepositories();
	});

	async function loadRepositories(): Promise<void> {
		snapshotsError = null;
		try {
			repositories = await listRepositories();
			if (repositories.length > 0 && !repositories.some((repo) => repo.id === repoID)) {
				repoID = repositories[0].id;
			}
			if (repoID) await loadSnapshots();
		} catch (error) {
			snapshotsError = actionErrorMessage(error);
		}
	}

	async function loadSnapshots(): Promise<void> {
		const current = repoID;
		if (!current) return;
		snapshotsLoading = true;
		snapshotsError = null;
		actionError = null;
		try {
			const loaded = await listSnapshots(current);
			if (repoID !== current) return;
			snapshots = loaded;
			if (selectedID && !loaded.some((snapshot) => snapshot.id === selectedID)) {
				clearSelection();
			} else if (selectedID) {
				await loadTree(selectedID, treePath);
			}
		} catch (error) {
			if (repoID === current) snapshotsError = actionErrorMessage(error);
		} finally {
			if (repoID === current) snapshotsLoading = false;
		}
	}

	async function changeRepository(event: Event): Promise<void> {
		repoID = (event.currentTarget as HTMLSelectElement).value;
		snapshots = [];
		nodes = [];
		snapshotsError = null;
		actionError = null;
		notice = null;
		clearSelection();
		await loadSnapshots();
	}

	function clearSelection(): void {
		selectedID = null;
		nodes = [];
		treePath = '/';
		treeError = null;
	}

	async function selectSnapshot(snapshot: Snapshot): Promise<void> {
		if (selectedID === snapshot.id) return;
		selectedID = snapshot.id;
		nodes = [];
		treeError = null;
		await loadTree(snapshot.id, '/');
	}

	async function loadTree(snapID: string, path: string): Promise<void> {
		treeLoading = true;
		treeError = null;
		actionError = null;
		try {
			const tree = await listSnapshotTree(repoID, snapID, path);
			if (selectedID !== snapID) return;
			treePath = tree.path || path;
			nodes = filterTreeNodes(tree.nodes, treePath);
		} catch (error) {
			if (selectedID === snapID) {
				treeError = actionErrorMessage(error);
				nodes = [];
			}
		} finally {
			if (selectedID === snapID) treeLoading = false;
		}
	}

	async function goToPath(path: string): Promise<void> {
		if (!selectedID) return;
		await loadTree(selectedID, path);
	}

	async function openDirectory(node: TreeNode): Promise<void> {
		if (!selectedID) return;
		await loadTree(selectedID, node.path || joinSnapshotPath(treePath, node.name));
	}

	async function downloadFile(node: TreeNode): Promise<void> {
		if (!selectedID) return;
		downloading = node.path;
		actionError = null;
		notice = null;
		try {
			const file = await downloadSnapshotFile(
				{ repoID, snapID: selectedID, path: node.path },
				getStoredToken(),
				downloadDeps
			);
			notice = `Downloaded ${file.filename} (${formatBytes(file.size)}).`;
		} catch (error) {
			actionError =
				error instanceof SnapshotDownloadError ? error.message : 'The download failed.';
		} finally {
			downloading = null;
		}
	}

	async function unlockRepositoryNow(): Promise<void> {
		if (!repoID) return;
		unlockBusy = true;
		actionError = null;
		notice = null;
		try {
			notice = unlockFeedback(await unlockRepository(repoID, false));
		} catch (error) {
			actionError = actionErrorMessage(error);
		} finally {
			unlockBusy = false;
		}
	}

	function openRestore(snapshot: Snapshot): void {
		restoreSnapshot = snapshot;
		restoreOpen = true;
	}

	function onRestoreQueued(run: Run): void {
		notice = restoreFeedback(run);
	}
</script>

<div class="space-y-6">
	<Card class="p-6 md:p-8">
		<div class="flex flex-wrap items-start justify-between gap-4">
			<div>
				<h1 class="text-2xl font-semibold tracking-tight">Snapshots</h1>
				<p class="mt-2 max-w-2xl text-sm text-slate-500 dark:text-slate-400">
					Browse restic snapshots, walk their file trees, download single files and queue a restore
					as a tracked run.
				</p>
			</div>
			<Badge variant="muted">{snapshots.length} snapshot{snapshots.length === 1 ? '' : 's'}</Badge>
		</div>

		<div class="mt-6 flex flex-wrap items-end gap-3">
			<div class="min-w-64 flex-1 space-y-2">
				<label class="text-sm font-medium" for="snapshot-repo">Repository</label>
				<select
					id="snapshot-repo"
					class="h-10 w-full rounded-lg border border-slate-300 bg-white px-3 text-sm text-slate-900 shadow-sm outline-none transition focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
					value={repoID}
					onchange={changeRepository}
					disabled={repositories.length === 0}
				>
					{#if repositories.length === 0}
						<option value="">No repositories configured</option>
					{/if}
					{#each repositories as repository (repository.id)}
						<option value={repository.id}>{repository.name} · {repository.type}</option>
					{/each}
				</select>
			</div>
			<Button variant="outline" onclick={() => loadSnapshots()} disabled={!repoID || snapshotsLoading}>
				{snapshotsLoading ? 'Refreshing…' : 'Refresh snapshots'}
			</Button>
			<Button
				variant="secondary"
				onclick={unlockRepositoryNow}
				disabled={!repoID || unlockBusy}
				title="Remove stale restic locks on this repository"
			>
				{unlockBusy ? 'Unlocking…' : 'Unlock repository'}
			</Button>
		</div>

		{#if repositories.length === 0 && !snapshotsError}
			<p class="mt-4 text-sm text-slate-500 dark:text-slate-400">
				Register a repository first — snapshot browsing uses its stored restic password.
			</p>
		{/if}
	</Card>

	{#if snapshotsError}
		<Alert variant="error" title="Snapshots unavailable">{snapshotsError}</Alert>
	{/if}
	{#if actionError}
		<Alert variant="error" title="Action failed">{actionError}</Alert>
	{/if}
	{#if notice}
		<Alert variant="success" title="Done">{notice}</Alert>
	{/if}

	<Card class="p-6">
		<div class="flex items-center justify-between gap-3">
			<h2 class="text-sm font-semibold">Snapshot inventory</h2>
			{#if selected}<Badge variant="default">Browsing {shortSnapshotId(selected)}</Badge>{/if}
		</div>

		{#if snapshotsLoading && snapshots.length === 0}
			<p class="mt-6 text-sm text-slate-500 dark:text-slate-400">Loading snapshots…</p>
		{:else if snapshots.length === 0}
			<p class="mt-6 text-sm text-slate-500 dark:text-slate-400">
				No snapshots found for this repository. Run a backup plan or refresh.
			</p>
		{:else}
			<div class="mt-4 overflow-x-auto">
				<table class="w-full min-w-[48rem] text-left text-sm">
					<caption class="sr-only">Snapshots in the selected repository</caption>
					<thead class="text-xs uppercase tracking-wide text-slate-500 dark:text-slate-400">
						<tr class="border-b border-slate-200 dark:border-slate-800">
							<th scope="col" class="py-2 pr-3 font-medium">ID</th>
							<th scope="col" class="py-2 pr-3 font-medium">Time</th>
							<th scope="col" class="py-2 pr-3 font-medium">Hostname</th>
							<th scope="col" class="py-2 pr-3 font-medium">Paths</th>
							<th scope="col" class="py-2 pr-3 font-medium">Tags</th>
							<th scope="col" class="py-2 text-right font-medium">Actions</th>
						</tr>
					</thead>
					<tbody>
						{#each snapshots as snapshot (snapshot.id)}
							<tr
								class={cn(
									'border-b border-slate-100 align-top last:border-0 dark:border-slate-800/60',
									selectedID === snapshot.id && 'bg-indigo-50 dark:bg-indigo-500/10'
								)}
							>
								<td class="py-3 pr-3">
									<button
										type="button"
										class="font-mono text-xs font-medium text-indigo-600 underline-offset-2 hover:underline dark:text-indigo-300"
										title={snapshot.id}
										onclick={() => selectSnapshot(snapshot)}
									>
										{shortSnapshotId(snapshot)}
									</button>
								</td>
								<td class="py-3 pr-3 whitespace-nowrap">{formatSnapshotTime(snapshot.time)}</td>
								<td class="py-3 pr-3">{snapshot.hostname ?? '—'}</td>
								<td class="py-3 pr-3">
									{#if snapshot.paths && snapshot.paths.length > 0}
										<ul class="space-y-0.5 font-mono text-xs">
											{#each snapshot.paths as path}
												<li>{path}</li>
											{/each}
										</ul>
									{:else}
										<span class="text-slate-400">—</span>
									{/if}
								</td>
								<td class="py-3 pr-3">
									<div class="flex flex-wrap gap-1">
										{#each snapshot.tags ?? [] as tag}
											<Badge variant="muted">{tag}</Badge>
										{:else}
											<span class="text-slate-400">—</span>
										{/each}
									</div>
								</td>
								<td class="py-3 text-right">
									<div class="flex justify-end gap-2">
										<Button
											variant="outline"
											size="sm"
											onclick={() => selectSnapshot(snapshot)}
											disabled={selectedID === snapshot.id}
										>
											Browse
										</Button>
										<Button size="sm" onclick={() => openRestore(snapshot)}>Restore</Button>
									</div>
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		{/if}
	</Card>

	{#if selected}
		<Card class="p-6">
			<div class="flex flex-wrap items-center justify-between gap-3">
				<div>
					<h2 class="text-sm font-semibold">File tree</h2>
					<p class="mt-1 font-mono text-xs text-slate-500 dark:text-slate-400">
						snapshot {shortSnapshotId(selected)} · {treePath}
					</p>
				</div>
				<div class="flex items-center gap-2">
					<Button
						variant="outline"
						size="sm"
						onclick={() => goToPath(parentSnapshotPath(treePath))}
						disabled={treeLoading || treePath === '/'}
					>
						Up one level
					</Button>
					<Button
						variant="ghost"
						size="sm"
						onclick={() => selectedID && loadTree(selectedID, treePath)}
						disabled={treeLoading}
					>
						{treeLoading ? 'Loading…' : 'Refresh tree'}
					</Button>
				</div>
			</div>

			<nav class="mt-4 flex flex-wrap items-center gap-1 text-sm" aria-label="Snapshot path breadcrumb">
				{#each breadcrumbs as crumb, index (crumb.path)}
					{#if index > 0}
						<span class="text-slate-400" aria-hidden="true">/</span>
					{/if}
					<button
						type="button"
						class={cn(
							'rounded px-1.5 py-0.5 font-mono text-xs hover:bg-slate-100 dark:hover:bg-slate-800',
							index === breadcrumbs.length - 1
								? 'text-slate-900 dark:text-slate-100'
								: 'text-slate-500 dark:text-slate-400'
						)}
						aria-current={index === breadcrumbs.length - 1 ? 'page' : undefined}
						onclick={() => goToPath(crumb.path)}
					>
						{crumb.label}
					</button>
				{/each}
			</nav>

			{#if treeError}
				<div class="mt-4"><Alert variant="error" title="Cannot list this directory">{treeError}</Alert></div>
			{:else if treeLoading && nodes.length === 0}
				<p class="mt-4 text-sm text-slate-500 dark:text-slate-400">Loading directory…</p>
			{:else if nodes.length === 0}
				<p class="mt-4 text-sm text-slate-500 dark:text-slate-400">This directory is empty.</p>
			{:else}
				<div class="mt-4 overflow-x-auto">
					<table class="w-full min-w-[32rem] text-left text-sm">
						<caption class="sr-only">Entries of {treePath} in the selected snapshot</caption>
						<thead class="text-xs uppercase tracking-wide text-slate-500 dark:text-slate-400">
							<tr class="border-b border-slate-200 dark:border-slate-800">
								<th scope="col" class="py-2 pr-3 font-medium">Name</th>
								<th scope="col" class="py-2 pr-3 font-medium">Type</th>
								<th scope="col" class="py-2 pr-3 font-medium">Size</th>
								<th scope="col" class="py-2 pr-3 font-medium">Modified</th>
								<th scope="col" class="py-2 text-right font-medium">Actions</th>
							</tr>
						</thead>
						<tbody>
							{#each nodes as node (node.path || node.name)}
								<tr class="border-b border-slate-100 last:border-0 dark:border-slate-800/60">
									<td class="py-2 pr-3">
										{#if isDirectoryNode(node)}
											<button
												type="button"
												class="flex items-center gap-2 font-medium text-indigo-600 hover:underline dark:text-indigo-300"
												onclick={() => openDirectory(node)}
											>
												<span aria-hidden="true">▸</span>{node.name}
											</button>
										{:else}
											<span class="flex items-center gap-2 font-mono text-xs">
												<span aria-hidden="true">·</span>{node.name}
											</span>
										{/if}
									</td>
									<td class="py-2 pr-3"><Badge variant="muted">{node.type}</Badge></td>
									<td class="py-2 pr-3 text-slate-500 dark:text-slate-400">
										{isDirectoryNode(node) ? '—' : formatBytes(node.size)}
									</td>
									<td class="py-2 pr-3 whitespace-nowrap text-slate-500 dark:text-slate-400">
										{formatSnapshotTime(node.mtime)}
									</td>
									<td class="py-2 text-right">
										{#if isDirectoryNode(node)}
											<Button variant="ghost" size="sm" onclick={() => openDirectory(node)}>Open</Button>
										{:else}
											<Button
												variant="outline"
												size="sm"
												onclick={() => downloadFile(node)}
												disabled={downloading !== null}
											>
												{downloading === node.path ? 'Downloading…' : 'Download'}
											</Button>
										{/if}
									</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
		</Card>
	{/if}
</div>

<RestoreDialog bind:open={restoreOpen} {repoID} snapshot={restoreSnapshot} onqueued={onRestoreQueued} />
