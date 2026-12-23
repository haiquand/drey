<script lang="ts">
	import { Badge } from '$lib/components/ui/badge';
	import { i18n } from '$lib/i18n/index.svelte';
	import {
		auditCommitSha,
		auditCountsSummary,
		auditStatusKey,
		auditStatusMeta,
		formatSyncTimestamp,
		shortCommitSha,
		type AuditLog
	} from '$lib/syncs/flow';
	import { cn } from '$lib/utils';

	interface Props {
		audits: AuditLog[];
		loading?: boolean;
		error?: string | null;
	}

	let { audits, loading = false, error = null }: Props = $props();

	const toneClass = {
		success:
			'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800/60 dark:bg-emerald-950/40 dark:text-emerald-300',
		warning:
			'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-800/60 dark:bg-amber-950/40 dark:text-amber-300',
		danger:
			'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800/60 dark:bg-rose-950/40 dark:text-rose-300',
		muted: 'border-border bg-muted text-muted-foreground'
	} as const;
</script>

<section class="space-y-3">
	<div class="flex flex-wrap items-end justify-between gap-2">
		<div>
			<h2 class="text-sm font-semibold">{i18n.t('gitops.audit.title')}</h2>
			<p class="mt-0.5 text-xs text-muted-foreground">
				{i18n.t('gitops.audit.description')}
			</p>
		</div>
		<a
			href="/activity?tab=audits"
			class="text-xs font-medium text-muted-foreground underline-offset-2 hover:text-foreground hover:underline"
		>
			{i18n.t('gitops.audit.openActivity')}
		</a>
	</div>

	{#if error}
		<div
			class="rounded-2xl border border-rose-200 bg-rose-50 px-4 py-3 text-xs text-rose-700 dark:border-rose-900/60 dark:bg-rose-950/35 dark:text-rose-300"
		>
			{error}
		</div>
	{:else if loading}
		<div class="rounded-2xl border border-border bg-card px-4 py-6 text-xs text-muted-foreground">
			{i18n.t('gitops.audit.loading')}
		</div>
	{:else if audits.length === 0}
		<div class="rounded-2xl border border-dashed border-border bg-card px-4 py-6 text-center text-xs text-muted-foreground">
			{i18n.t('gitops.audit.empty')}
		</div>
	{:else}
		<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
			<div class="overflow-x-auto">
				<table class="w-full min-w-[720px] text-left text-xs">
					<caption class="sr-only">{i18n.t('gitops.audit.title')}</caption>
					<thead class="bg-muted/50 text-[10px] uppercase tracking-wide text-muted-foreground">
						<tr>
							<th scope="col" class="px-4 py-2.5 font-medium">
								{i18n.t('gitops.audit.columns.time')}
							</th>
							<th scope="col" class="px-4 py-2.5 font-medium">
								{i18n.t('gitops.audit.columns.trigger')}
							</th>
							<th scope="col" class="px-4 py-2.5 font-medium">
								{i18n.t('gitops.audit.columns.status')}
							</th>
							<th scope="col" class="px-4 py-2.5 font-medium">
								{i18n.t('gitops.audit.columns.action')}
							</th>
							<th scope="col" class="px-4 py-2.5 font-medium">
								{i18n.t('gitops.audit.columns.actor')}
							</th>
							<th scope="col" class="px-4 py-2.5 font-medium">
								{i18n.t('gitops.audit.columns.commit')}
							</th>
							<th scope="col" class="px-4 py-2.5 font-medium">
								{i18n.t('gitops.audit.columns.counts')}
							</th>
						</tr>
					</thead>
					<tbody>
						{#each audits as audit (audit.id)}
							{@const meta = auditStatusMeta(audit.status)}
							{@const counts = auditCountsSummary(audit)}
							<tr class="border-t border-border align-top">
								<td class="whitespace-nowrap px-4 py-2.5 tabular-nums text-muted-foreground">
									{formatSyncTimestamp(audit.created_at)}
								</td>
								<td class="px-4 py-2.5">
									<Badge variant="outline" class="rounded-full text-[10px] font-medium">
										{audit.trigger || '—'}
									</Badge>
								</td>
								<td class="px-4 py-2.5">
									<span
										class={cn(
											'inline-flex items-center rounded-full border px-2 py-0.5 text-[10px] font-medium',
											toneClass[meta.tone as keyof typeof toneClass] ?? toneClass.muted
										)}
									>
										{i18n.t(auditStatusKey(audit.status))}
									</span>
								</td>
								<td class="px-4 py-2.5 font-mono text-[11px] text-foreground">{audit.action}</td>
								<td class="px-4 py-2.5 text-muted-foreground">{audit.actor || '—'}</td>
								<td class="whitespace-nowrap px-4 py-2.5 font-mono text-[11px] text-muted-foreground">
									{shortCommitSha(auditCommitSha(audit))}
								</td>
								<td class="px-4 py-2.5 font-mono text-[11px] text-muted-foreground">
									{counts || '—'}
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		</div>
	{/if}

	<p class="text-[11px] text-muted-foreground">{i18n.t('gitops.audit.viewAll')}</p>
</section>
