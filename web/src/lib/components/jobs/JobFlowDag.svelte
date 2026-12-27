<script lang="ts">
	import CheckIcon from '@lucide/svelte/icons/check';
	import XIcon from '@lucide/svelte/icons/x';
	import HandIcon from '@lucide/svelte/icons/hand';
	import LoaderCircleIcon from '@lucide/svelte/icons/loader-circle';
	import Clock3Icon from '@lucide/svelte/icons/clock-3';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import MinusIcon from '@lucide/svelte/icons/minus';
	import BanIcon from '@lucide/svelte/icons/ban';
	import SkipForwardIcon from '@lucide/svelte/icons/skip-forward';
	import TimerIcon from '@lucide/svelte/icons/timer';
	import ArrowRightLeftIcon from '@lucide/svelte/icons/arrow-right-left';
	import { i18n } from '$lib/i18n/index.svelte';
	import {
		formatDuration,
		isContinueOnAlways,
		layoutJobGraph,
		sanitizeWarningMessage,
		stepCopySummary,
		stepStatusKey,
		type Job,
		type JobStepRun
	} from '$lib/jobs/flow';
	import { cn } from '$lib/utils';

	interface Props {
		job: Pick<Job, 'mode' | 'definition'>;
		steps?: JobStepRun[] | null;
		selectedStep?: string | null;
		repoNamesById?: Record<string, string>;
		onSelect?: (stepId: string) => void;
		class?: string;
	}

	let {
		job,
		steps = null,
		selectedStep = null,
		repoNamesById = {},
		onSelect,
		class: className = ''
	}: Props = $props();

	const layout = $derived(layoutJobGraph(job));
	const stepById = $derived.by(() => {
		const map = new Map<string, JobStepRun>();
		for (const step of steps ?? []) map.set(step.step_id, step);
		return map;
	});

	function statusOf(stepId: string): string {
		return stepById.get(stepId)?.status ?? 'pending';
	}

	function edgeTone(from: string): 'success' | 'warning' | 'danger' | 'muted' {
		const status = statusOf(from);
		if (status === 'completed' || status === 'completed_with_warnings') return 'success';
		if (status === 'failed' || status === 'timed_out' || status === 'interrupted') return 'danger';
		if (status === 'waiting_approval' || status === 'running') return 'warning';
		return 'muted';
	}

	function edgeStroke(from: string): string {
		switch (edgeTone(from)) {
			case 'success':
				return '#10b981';
			case 'warning':
				return '#f59e0b';
			case 'danger':
				return '#f43f5e';
			default:
				return '#a1a1aa';
		}
	}

	function nodeTone(status: string): {
		box: string;
		icon: string;
		kind: string;
		spin?: boolean;
	} {
		switch (status) {
			case 'completed':
				return {
					box: 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800/60 dark:bg-emerald-950/40 dark:text-emerald-300',
					icon: 'check',
					kind: ''
				};
			case 'completed_with_warnings':
				return {
					box: 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-800/60 dark:bg-amber-950/40 dark:text-amber-300',
					icon: 'warning',
					kind: ''
				};
			case 'waiting_approval':
				return {
					box: 'border-amber-300 bg-amber-50 text-amber-700 dark:border-amber-800/70 dark:bg-amber-950/40 dark:text-amber-300',
					icon: 'hand',
					kind: ''
				};
			case 'running':
				return {
					box: 'border-zinc-300 bg-zinc-100 text-zinc-700 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200',
					icon: 'running',
					kind: '',
					spin: true
				};
			case 'failed':
			case 'timed_out':
			case 'interrupted':
				return {
					box: 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800/60 dark:bg-rose-950/40 dark:text-rose-300',
					icon: 'failed',
					kind: ''
				};
			case 'skipped':
				return {
					box: 'border-border bg-muted text-muted-foreground',
					icon: 'skipped',
					kind: ''
				};
			case 'canceled':
				return {
					box: 'border-border bg-muted text-muted-foreground',
					icon: 'canceled',
					kind: ''
				};
			default:
				return {
					box: 'border-border bg-muted/60 text-muted-foreground',
					icon: 'pending',
					kind: ''
				};
		}
	}

	function nodeDuration(stepId: string): string {
		const step = stepById.get(stepId);
		if (!step?.started_at) return '—';
		return formatDuration(step.started_at, step.finished_at);
	}
</script>

<div class={cn('overflow-x-auto pb-1', className)} data-job-flow>
	{#if layout.steps.length === 0}
		<p class="py-8 text-center text-sm text-muted-foreground">{i18n.t('jobs.detail.flowEmpty')}</p>
	{:else}
		<div
			class="relative mx-auto"
			style={`width:${layout.width}px;height:${layout.height}px`}
			data-job-dag
		>
			<svg
				class="pointer-events-none absolute left-0 top-0 overflow-visible"
				width={layout.width}
				height={layout.height}
				viewBox={`0 0 ${layout.width} ${layout.height}`}
				aria-hidden="true"
			>
				<defs>
					<marker id="job-dag-arrow-success" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
						<path d="M 0 0 L 8 4 L 0 8 z" fill="#10b981" />
					</marker>
					<marker id="job-dag-arrow-warning" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
						<path d="M 0 0 L 8 4 L 0 8 z" fill="#f59e0b" />
					</marker>
					<marker id="job-dag-arrow-danger" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
						<path d="M 0 0 L 8 4 L 0 8 z" fill="#f43f5e" />
					</marker>
					<marker id="job-dag-arrow-muted" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
						<path d="M 0 0 L 8 4 L 0 8 z" fill="#a1a1aa" />
					</marker>
				</defs>
				{#each layout.edges as edge (`${edge.from}->${edge.to}`)}
					<path
						d={edge.path}
						fill="none"
						stroke={edgeStroke(edge.from)}
						stroke-width="1.5"
						stroke-linecap="round"
						stroke-dasharray={['pending', 'skipped'].includes(statusOf(edge.from)) ? '5 5' : undefined}
						marker-end={`url(#job-dag-arrow-${edgeTone(edge.from)})`}
						opacity="0.9"
					/>
				{/each}
			</svg>

			{#each layout.nodes as node (node.id)}
				{@const step = layout.steps.find((candidate) => candidate.id === node.id)}
				{@const runStep = stepById.get(node.id)}
				{@const status = runStep?.status ?? 'pending'}
				{@const meta = nodeTone(status)}
				{@const selected = selectedStep === node.id}
				{@const error = sanitizeWarningMessage(runStep?.error_msg)}
				<button
					type="button"
					class={cn(
						'absolute rounded-2xl border bg-card px-3 py-2.5 text-left shadow-xs transition-all hover:border-zinc-400 dark:hover:border-zinc-600',
						selected
							? 'border-zinc-900 ring-2 ring-zinc-900/10 dark:border-zinc-100 dark:ring-zinc-100/15'
							: 'border-border',
						['pending', 'skipped'].includes(status) && 'opacity-75'
					)}
					style={`left:${node.x}px;top:${node.y}px;width:${node.width}px;height:${node.height}px`}
					data-flow-node={node.id}
					data-step-status={status}
					aria-pressed={selected}
					aria-label={`${step?.id ?? node.id} · ${step?.action ?? ''}`}
					onclick={() => onSelect?.(node.id)}
				>
					<div class="flex items-start gap-2">
						<span class={cn('flex size-7 shrink-0 items-center justify-center rounded-full border', meta.box)}>
							{#if meta.icon === 'check'}
								<CheckIcon class="size-3.5" aria-hidden="true" />
							{:else if meta.icon === 'warning'}
								<TriangleAlertIcon class="size-3.5" aria-hidden="true" />
							{:else if meta.icon === 'hand'}
								<HandIcon class="size-3.5" aria-hidden="true" />
							{:else if meta.icon === 'running'}
								<LoaderCircleIcon class="size-3.5 animate-spin" aria-hidden="true" />
							{:else if meta.icon === 'failed'}
								<XIcon class="size-3.5" aria-hidden="true" />
							{:else if meta.icon === 'skipped'}
								<SkipForwardIcon class="size-3.5" aria-hidden="true" />
							{:else if meta.icon === 'canceled'}
								<BanIcon class="size-3.5" aria-hidden="true" />
							{:else if meta.icon === 'pending'}
								<Clock3Icon class="size-3.5" aria-hidden="true" />
							{:else}
								<MinusIcon class="size-3.5" aria-hidden="true" />
							{/if}
						</span>
						<span class="min-w-0 flex-1">
							<span class="flex items-center gap-2">
								<span class="truncate text-[13px] font-semibold">{step?.id ?? node.id}</span>
								<span class="ml-auto inline-flex shrink-0 items-center gap-1 font-mono text-[10px] tabular-nums text-muted-foreground">
									<TimerIcon class="size-3" aria-hidden="true" />
									{nodeDuration(node.id)}
								</span>
							</span>
							<span class="mt-0.5 flex items-center gap-1 truncate font-mono text-[11px] text-muted-foreground">
								{#if step?.action === 'copy'}
									<ArrowRightLeftIcon class="size-3 shrink-0" aria-hidden="true" />
								{/if}
								<span class="truncate">
									{step?.action === 'copy' && stepCopySummary(step, repoNamesById)
										? stepCopySummary(step, repoNamesById)
										: (step?.action ?? 'unknown')}
								</span>
							</span>
							{#if error}
								<span class="mt-0.5 block truncate text-[11px] text-rose-600 dark:text-rose-400" title={error}>
									{error}
								</span>
							{:else}
								<span class="mt-0.5 flex items-center gap-1.5 truncate text-[11px] text-muted-foreground">
									<span class="truncate">{i18n.t(stepStatusKey(status))}</span>
									{#if step?.continueOn}
										<span
											class={cn(
												'shrink-0 rounded-full border px-1.5 py-0 font-mono text-[9.5px] leading-4',
												isContinueOnAlways(step)
													? 'border-amber-300 bg-amber-50 text-amber-800 dark:border-amber-800/70 dark:bg-amber-950/40 dark:text-amber-300'
													: 'border-border bg-muted text-muted-foreground'
											)}
											title={isContinueOnAlways(step) ? i18n.t('jobs.detail.continueOnAlwaysHint') : undefined}
											data-continue-on={step.continueOn}
										>
											{step.continueOn}
										</span>
									{/if}
								</span>
							{/if}
						</span>
					</div>
				</button>
			{/each}
		</div>
	{/if}
</div>
