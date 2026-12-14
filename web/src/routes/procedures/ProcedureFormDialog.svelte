<script lang="ts">
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import Input from '$lib/components/Input.svelte';
	import ScheduleFields from '$lib/components/ScheduleFields.svelte';
	import type { Hook } from '$lib/hooks/flow';
	import {
		HOOK_TRIGGERS,
		PROCEDURE_MODES,
		emptyProcedureForm,
		procedureTemplate,
		procedureToForm,
		type HookSelection,
		type Procedure,
		type ProcedureFormValues,
		type ProcedureMode
	} from '$lib/procedures/flow';
	import type { ScheduleFormValues } from '$lib/schedule';

	interface Props {
		open?: boolean;
		mode: 'create' | 'edit';
		procedure?: Procedure | null;
		availableHooks: Hook[];
		saving?: boolean;
		error?: string | null;
		onSubmit: (values: ProcedureFormValues) => Promise<boolean>;
	}

	let {
		open = $bindable(false),
		mode,
		procedure = null,
		availableHooks,
		saving = false,
		error = null,
		onSubmit
	}: Props = $props();

	let name = $state('');
	let formMode = $state<ProcedureMode>('graph');
	let definition = $state('');
	let hooks = $state<HookSelection>(emptyProcedureForm().hooks);
	let schedule = $state<ScheduleFormValues>(emptyProcedureForm().schedule);
	let lastKey = $state('');

	$effect(() => {
		const key = open ? (procedure?.id ?? 'new') : '';
		if (key === lastKey) return;
		lastKey = key;
		if (!key) return;
		const values = procedure ? procedureToForm(procedure) : emptyProcedureForm();
		name = values.name;
		formMode = values.mode;
		definition = values.definition;
		hooks = values.hooks;
		schedule = { ...values.schedule };
	});

	function changeMode(event: Event): void {
		const next = (event.currentTarget as HTMLSelectElement).value as ProcedureMode;
		if (next !== 'graph' && next !== 'stages') return;
		const previousTemplate = procedureTemplate(formMode).trim();
		formMode = next;
		if (definition.trim() === previousTemplate) definition = procedureTemplate(next);
	}

	function useTemplate(): void {
		definition = procedureTemplate(formMode);
	}

	function toggleHook(trigger: keyof HookSelection, hookId: string, checked: boolean): void {
		const current = hooks[trigger];
		hooks[trigger] = checked
			? [...new Set([...current, hookId])]
			: current.filter((id) => id !== hookId);
	}

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		const saved = await onSubmit({
			name,
			mode: formMode,
			definition,
			hooks,
			schedule: { ...schedule }
		});
		if (saved) open = false;
	}
</script>

<Dialog
	bind:open
	title={mode === 'create' ? 'Create procedure' : 'Edit procedure'}
	description={mode === 'create'
		? 'Define a graph or stages workflow. Steps are validated when you save.'
		: 'Update the workflow definition and its lifecycle hooks.'}
>
	<form class="space-y-4" onsubmit={submit}>
		<div class="grid gap-4 sm:grid-cols-2">
			<div class="space-y-2">
				<label class="text-sm font-medium" for="procedure-name">Name</label>
				<Input id="procedure-name" bind:value={name} placeholder="nightly-verify" autocomplete="off" required />
			</div>
			<div class="space-y-2">
				<label class="text-sm font-medium" for="procedure-mode">Mode</label>
				<select
					id="procedure-mode"
					value={formMode}
					onchange={changeMode}
					class="h-10 w-full rounded-lg border border-slate-300 bg-white px-3 text-sm text-slate-900 shadow-sm outline-none transition focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
				>
					{#each PROCEDURE_MODES as option (option.value)}
						<option value={option.value}>{option.label} — {option.hint}</option>
					{/each}
				</select>
			</div>
		</div>

		<div class="space-y-2">
			<div class="flex flex-wrap items-center justify-between gap-2">
				<label class="text-sm font-medium" for="procedure-definition">Definition (JSON)</label>
				<Button variant="ghost" size="sm" onclick={useTemplate}>Use {formMode} template</Button>
			</div>
			<textarea
				id="procedure-definition"
				bind:value={definition}
				rows="14"
				spellcheck={false}
				class="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 font-mono text-xs leading-relaxed text-slate-900 shadow-sm outline-none transition placeholder:text-slate-400 focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
			></textarea>
			<p class="text-xs text-slate-500 dark:text-slate-400">
				{formMode === 'graph'
					? 'Graph mode: a "steps" array; connect steps with "depends".'
					: 'Stages mode: a "stages" array of ordered groups, each with a "steps" array.'}
				Actions: plan, backup, check, forget, approval. No DAG canvas — the JSON is the source of truth.
			</p>
		</div>

		<div class="space-y-3">
			<div class="flex items-center justify-between gap-2">
				<p class="text-sm font-medium">Lifecycle hooks</p>
				<Badge variant="muted">
					{hooks.on_start.length + hooks.on_success.length + hooks.on_failure.length} selected
				</Badge>
			</div>
			<div class="grid gap-3 sm:grid-cols-3">
				{#each HOOK_TRIGGERS as trigger (trigger)}
					<fieldset class="rounded-lg border border-slate-200 p-3 dark:border-slate-800">
						<legend class="px-1 font-mono text-xs text-slate-500 dark:text-slate-400">{trigger}</legend>
						{#if availableHooks.length === 0}
							<p class="text-xs text-slate-500 dark:text-slate-400">No hooks defined yet.</p>
						{:else}
							<div class="space-y-2">
								{#each availableHooks as hook (hook.id)}
									<label class="flex items-start gap-2 text-xs">
										<input
											type="checkbox"
											class="mt-0.5 h-3.5 w-3.5 rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
											checked={hooks[trigger].includes(hook.id)}
											onchange={(event) =>
												toggleHook(trigger, hook.id, event.currentTarget.checked)}
										/>
										<span>
											{hook.name}
											{#if !hook.enabled}<span class="text-slate-400"> (disabled)</span>{/if}
										</span>
									</label>
								{/each}
							</div>
						{/if}
					</fieldset>
				{/each}
			</div>
		</div>

		<ScheduleFields idPrefix="procedure-schedule" bind:schedule />

		{#if error}<Alert variant="error" title="Procedure not saved">{error}</Alert>{/if}

		<div class="flex justify-end">
			<Button type="submit" disabled={saving}>
				{saving ? 'Saving…' : mode === 'create' ? 'Create procedure' : 'Save changes'}
			</Button>
		</div>
	</form>
</Dialog>
