<script lang="ts">
	import { untrack } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import { Input } from '$lib/components/ui/input';
	import {
		buildApplyRequest,
		fieldDiffSummary,
		formatSyncTimestamp,
		groupPlanItems,
		PLAN_GROUPS,
		requiredRepoConfirmNames,
		evaluateApplyConfirmation,
		shortCommitSha,
		type ApplyGitSyncRequest,
		type GitSync,
		type PlanGroup,
		type PlanItem,
		type SyncPlan
	} from '$lib/syncs/flow';

	interface Props {
		open?: boolean;
		sync?: GitSync | null;
		plan?: SyncPlan | null;
		loading?: boolean;
		applying?: boolean;
		error?: string | null;
		onRefresh?: () => void | Promise<void>;
		onApply: (request: ApplyGitSyncRequest) => Promise<boolean>;
	}

	let {
		open = $bindable(false),
		sync = null,
		plan = null,
		loading = false,
		applying = false,
		error = null,
		onRefresh,
		onApply
	}: Props = $props();

	let confirmDeletes = $state(false);
	let confirmRepoNames = $state<Record<string, string>>({});
	let lastPlanKey = '';

	const grouped = $derived(groupPlanItems(plan?.items));
	const requiredNames = $derived(requiredRepoConfirmNames(plan));
	const readiness = $derived(
		evaluateApplyConfirmation(plan, { confirmDeletes, confirmRepoNames })
	);
	const counts = $derived(plan?.counts);
	const syncName = $derived(sync?.name ?? plan?.sync_name ?? 'GitOps sync');

	$effect(() => {
		const isOpen = open;
		const currentPlan = plan;
		const syncId = sync?.id ?? '';
		if (!isOpen) {
			untrack(() => {
				lastPlanKey = '';
				confirmDeletes = false;
				confirmRepoNames = {};
			});
			return;
		}
		const key = `${syncId}:${currentPlan?.commit_sha ?? ''}:${currentPlan?.generated_at ?? ''}`;
		if (key === untrack(() => lastPlanKey)) return;
		lastPlanKey = key;
		untrack(() => {
			confirmDeletes = false;
			confirmRepoNames = {};
		});
	});

	function groupLabel(group: PlanGroup): string {
		switch (group) {
			case 'create':
				return 'Create';
			case 'update':
				return 'Update';
			case 'delete':
				return 'Delete';
			case 'conflict':
				return 'Conflict';
			case 'warning':
				return 'Warning';
		}
	}

	function groupTone(group: PlanGroup): 'success' | 'default' | 'danger' | 'warning' {
		switch (group) {
			case 'create':
				return 'success';
			case 'update':
				return 'default';
			case 'delete':
				return 'danger';
			case 'conflict':
				return 'danger';
			case 'warning':
				return 'warning';
		}
	}

	function updateRepoConfirm(name: string, value: string): void {
		confirmRepoNames = { ...confirmRepoNames, [name]: value };
	}

	function itemFields(item: PlanItem) {
		return item.fields ?? [];
	}

	async function apply(): Promise<void> {
		if (!plan || !readiness.ready || applying) return;
		const request = buildApplyRequest(plan, { confirmDeletes, confirmRepoNames });
		const ok = await onApply(request);
		if (ok) {
			confirmDeletes = false;
			confirmRepoNames = {};
			open = false;
		}
	}
</script>

<Dialog
	bind:open
	maxWidth="max-w-4xl"
	title={`Diff & apply — ${syncName}`}
	description="Review every create, update, delete, conflict and warning before converging the database."
>
	<div class="space-y-4">
		{#if error}
			<Alert variant="error" title="Plan or apply failed">{error}</Alert>
		{/if}

		<div class="flex flex-wrap items-center justify-between gap-2">
			{#if plan}
				<div class="flex flex-wrap items-center gap-2 text-xs text-slate-500 dark:text-slate-400">
					<span>Commit</span>
					<span class="font-mono font-semibold text-slate-700 dark:text-slate-200" title={plan.commit_sha}>
						{shortCommitSha(plan.commit_sha)}
					</span>
					<span aria-hidden="true">·</span>
					<span>Generated {formatSyncTimestamp(plan.generated_at)}</span>
					<Badge variant="muted" class="font-mono">{plan.managed_by}</Badge>
				</div>
			{:else}
				<p class="text-xs text-slate-500 dark:text-slate-400">No plan loaded yet.</p>
			{/if}
			{#if onRefresh}
				<Button
					variant="outline"
					size="sm"
					disabled={loading || applying}
					onclick={() => void onRefresh?.()}
				>
					{loading ? 'Planning…' : 'Refresh plan'}
				</Button>
			{/if}
		</div>

		{#if loading}
			<p class="rounded-xl border border-slate-200 p-6 text-sm text-slate-500 dark:border-slate-800 dark:text-slate-400">
				Pulling the latest commit and computing the plan…
			</p>
		{:else if !plan}
			<p class="rounded-xl border border-dashed border-slate-300 p-6 text-center text-sm text-slate-500 dark:border-slate-700 dark:text-slate-400">
				Run Plan to fetch the latest commit and compute a diff.
			</p>
		{:else}
			<div class="grid grid-cols-2 gap-2 sm:grid-cols-5">
				{#each PLAN_GROUPS as group (group)}
					<div class="rounded-lg border border-slate-200 p-3 dark:border-slate-800">
						<p class="text-xs uppercase tracking-wide text-slate-500 dark:text-slate-400">
							{groupLabel(group)}
						</p>
						<p class="mt-1 text-xl font-semibold">{grouped[group].length}</p>
					</div>
				{/each}
			</div>
			{#if counts}
				<p class="text-xs text-slate-500 dark:text-slate-400">
					{counts.unchanged} unchanged item{counts.unchanged === 1 ? '' : 's'} not shown.
				</p>
			{/if}

			{#if readiness.blockedByConflicts || plan.has_conflicts}
				<Alert variant="error" title="Conflicts block apply">
					This plan contains <code>managed_by</code> conflicts. Resolve them in Git or detach the
					conflicting UI-managed entities before applying. Apply is disabled.
				</Alert>
			{/if}

			{#if plan.has_deletes}
				<Alert variant="warning" title="Delete confirmation required">
					<label class="flex items-start gap-2 text-sm">
						<input
							type="checkbox"
							bind:checked={confirmDeletes}
							class="mt-0.5 h-4 w-4 rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
						/>
						<span>
							I understand delete items will be removed; repositories are detached without deleting
							disk data
						</span>
					</label>
				</Alert>
			{/if}

			{#if plan.has_repo_warnings || requiredNames.length > 0}
				<Alert variant="warning" title="Repository name confirmation required">
					<p>
						One or more repositories target a non-empty non-restic directory. Type each exact
						repository name to confirm initialization.
					</p>
					<div class="mt-3 space-y-3">
						{#each requiredNames as repoName, index (repoName)}
							<div class="space-y-1">
								<label class="text-xs font-medium" for={`confirm-repo-${index}`}>
									Confirm repository <code class="font-mono">{repoName}</code>
								</label>
								<Input
									id={`confirm-repo-${index}`}
									name={`confirm_repo_${repoName}`}
									value={confirmRepoNames[repoName] ?? ''}
									oninput={(event) =>
										updateRepoConfirm(
											repoName,
											(event.currentTarget as HTMLInputElement | null)?.value ?? ''
										)}
									placeholder={`Type ${repoName} exactly`}
									autocomplete="off"
									spellcheck={false}
								/>
								{#if readiness.missingRepoNames.includes(repoName)}
									<p class="text-xs text-amber-700 dark:text-amber-300">
										Enter the exact name <code>{repoName}</code> to enable Apply.
									</p>
								{/if}
							</div>
						{/each}
					</div>
				</Alert>
			{/if}

			{#if !readiness.ready && readiness.reasons.length > 0}
				<ul class="list-disc space-y-1 pl-5 text-xs text-slate-600 dark:text-slate-300">
					{#each readiness.reasons as reason (reason)}
						<li>{reason}</li>
					{/each}
				</ul>
			{/if}

			<div class="space-y-4">
				{#each PLAN_GROUPS as group (group)}
					{#if grouped[group].length > 0}
						<section class="space-y-2">
							<div class="flex items-center gap-2">
								<Badge variant={groupTone(group)}>{groupLabel(group)}</Badge>
								<span class="text-xs text-slate-500 dark:text-slate-400">
									{grouped[group].length} item{grouped[group].length === 1 ? '' : 's'}
								</span>
							</div>
							<div class="space-y-2">
								{#each grouped[group] as item, itemIndex (`${item.entity_type}:${item.name}:${itemIndex}`)}
									<div class="rounded-xl border border-slate-200 p-3 dark:border-slate-800">
										<div class="flex flex-wrap items-center gap-2">
											<Badge variant={groupTone(group)}>{groupLabel(group)}</Badge>
											<span class="font-mono text-xs text-slate-500 dark:text-slate-400">
												{item.entity_type}
											</span>
											<span class="font-medium">{item.name}</span>
											{#if item.requires_repo_confirm}
												<Badge variant="warning">repo confirmation</Badge>
											{/if}
										</div>
										{#if item.reason}
											<p class="mt-1 text-xs text-slate-600 dark:text-slate-300">{item.reason}</p>
										{/if}
										{#if itemFields(item).length > 0}
											<ul class="mt-2 space-y-1 border-t border-slate-100 pt-2 dark:border-slate-800">
												{#each itemFields(item) as field, fieldIndex (`${field.field}:${fieldIndex}`)}
													<li class="break-all font-mono text-xs text-slate-600 dark:text-slate-300">
														{fieldDiffSummary(field)}
													</li>
												{/each}
											</ul>
										{/if}
									</div>
								{/each}
							</div>
						</section>
					{/if}
				{/each}
			</div>
		{/if}

		<div class="flex flex-wrap justify-end gap-2 border-t border-slate-200 pt-4 dark:border-slate-800">
			<Button variant="outline" disabled={applying} onclick={() => (open = false)}>Close</Button>
			<Button
				variant="primary"
				disabled={applying || loading || !readiness.ready || !plan}
				title={readiness.ready ? 'Apply this plan' : readiness.reasons.join(' ')}
				onclick={() => void apply()}
			>
				{applying ? 'Applying…' : 'Apply plan'}
			</Button>
		</div>
	</div>
</Dialog>
