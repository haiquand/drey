<script lang="ts">
	import { untrack } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import { Label } from '$lib/components/ui/label';
	import { Textarea } from '$lib/components/ui/textarea';
	import { createLatestRequestGuard } from '$lib/async/latest-request';
	import { createJobsApi } from '$lib/jobs/client';
	import {
		createJobYamlState,
		describeError,
		jobYamlTemplate,
		loadJobYaml,
		type Job
	} from '$lib/jobs/flow';

	interface Props {
		open?: boolean;
		mode: 'create' | 'edit';
		job?: Job | null;
		jobId?: string | null;
		saving?: boolean;
		error?: string | null;
		onSave: (yaml: string) => Promise<boolean>;
		onFormat: (yaml: string) => Promise<string>;
	}

	let {
		open = $bindable(false),
		mode,
		job = null,
		jobId = null,
		saving = false,
		error = null,
		onSave,
		onFormat
	}: Props = $props();

	const api = createJobsApi();
	const yamlState = createJobYamlState();
	const formatGuard = createLatestRequestGuard();

	let yaml = $state('');
	let localError = $state<string | null>(null);
	let formatNotice = $state<string | null>(null);
	let loading = $state(false);
	let formatting = $state(false);
	let lastKey = '';

	$effect(() => {
		const isOpen = open;
		const currentMode = mode;
		const targetId = jobId ?? job?.id ?? '';
		if (!isOpen) {
			untrack(() => {
				lastKey = '';
				loading = false;
				formatting = false;
				formatGuard.reset();
			});
			return;
		}
		const key = `${currentMode}:${targetId}`;
		if (key === untrack(() => lastKey)) return;
		lastKey = key;
		untrack(() => {
			localError = null;
			formatNotice = null;
			formatting = false;
			formatGuard.reset();
			if (currentMode === 'edit' && targetId) {
				loading = true;
				yaml = '';
				void loadForEdit(targetId, key);
			} else {
				loading = false;
				yaml = jobYamlTemplate();
			}
		});
	});

	async function loadForEdit(id: string, key: string): Promise<void> {
		const loaded = await loadJobYaml(yamlState, api, id);
		if (lastKey !== key) return;
		loading = false;
		if (loaded !== null) {
			yaml = loaded;
			localError = null;
		} else {
			yaml = '';
			localError = yamlState.error ?? 'Could not load job YAML.';
		}
	}

	async function loadFile(event: Event): Promise<void> {
		const input = event.currentTarget as HTMLInputElement;
		const file = input.files?.[0];
		if (!file) return;
		try {
			yaml = await file.text();
			localError = null;
			formatNotice = null;
		} catch (readError) {
			localError = readError instanceof Error ? readError.message : 'Could not read the file.';
		}
		input.value = '';
	}

	function useTemplate(): void {
		if (loading || saving || formatting) return;
		yaml = jobYamlTemplate();
		localError = null;
		formatNotice = null;
	}

	async function formatYaml(): Promise<void> {
		if (loading || formatting) return;
		if (yaml.trim() === '') {
			localError = 'Paste a Job YAML document first.';
			formatNotice = null;
			return;
		}
		const submitted = yaml;
		formatting = true;
		localError = null;
		formatNotice = null;
		const { token } = formatGuard.next();
		try {
			const formatted = await onFormat(submitted);
			if (!formatGuard.isLatest(token) || !open || yaml !== submitted) return;
			yaml = formatted;
			formatNotice = 'YAML is valid and formatted.';
		} catch (formatError) {
			if (!formatGuard.isLatest(token) || !open || yaml !== submitted) return;
			localError = describeError(formatError);
		} finally {
			if (formatGuard.isLatest(token)) formatting = false;
		}
	}

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (loading) return;
		if (yaml.trim() === '') {
			localError = 'Paste a Job YAML document first.';
			formatNotice = null;
			return;
		}
		localError = null;
		formatNotice = null;
		const saved = await onSave(yaml);
		if (saved) open = false;
	}
</script>

<Dialog
	bind:open
	title={mode === 'create' ? 'Create job' : 'Edit job YAML'}
	description={mode === 'create'
		? 'Author a version 1 Job YAML document. Backup, repository and hook references resolve by name when you save.'
		: 'Edit the canonical Job YAML directly. Saving replaces the stored definition, hooks and embedded schedule.'}
	maxWidth="max-w-3xl"
>
	<form class="space-y-4" onsubmit={submit}>
		<div class="space-y-2">
			<div class="flex flex-wrap items-center justify-between gap-2">
				<Label for="job-yaml-editor">Job YAML</Label>
				<div class="flex items-center gap-3">
					{#if mode === 'create'}
						<button
							type="button"
							class="text-xs font-medium text-indigo-600 hover:underline disabled:pointer-events-none disabled:opacity-50 dark:text-indigo-300"
							disabled={loading || saving || formatting}
							onclick={useTemplate}
						>
							Use template
						</button>
					{/if}
					<label
						class="cursor-pointer text-xs font-medium text-indigo-600 hover:underline dark:text-indigo-300"
						class:pointer-events-none={loading || saving || formatting}
						class:opacity-50={loading || saving || formatting}
					>
						Load from file
						<input
							class="sr-only"
							type="file"
							accept=".yaml,.yml,text/yaml"
							disabled={loading || saving || formatting}
							onchange={loadFile}
						/>
					</label>
				</div>
			</div>
			<Textarea
				id="job-yaml-editor"
				class="min-h-[20rem] font-mono text-xs leading-relaxed"
				placeholder={jobYamlTemplate()}
				bind:value={yaml}
				spellcheck={false}
				disabled={loading || saving || formatting}
				required
			/>
			{#if loading}
				<p class="text-xs text-slate-500 dark:text-slate-400">Loading canonical YAML…</p>
			{:else}
				<p class="text-xs text-slate-500 dark:text-slate-400">
					Supported actions: <span class="font-mono">backup</span>,
					<span class="font-mono">check</span>, <span class="font-mono">forget</span>,
					<span class="font-mono">approval</span>. Arbitrary shell commands are rejected.
				</p>
			{/if}
		</div>

		{#if formatNotice}
			<Alert variant="success" title="Valid YAML">{formatNotice}</Alert>
		{/if}
		{#if localError}
			<Alert variant="error" title="YAML not saved">{localError}</Alert>
		{/if}
		{#if error}<Alert variant="error" title="Job not saved">{error}</Alert>{/if}

		<div class="flex flex-wrap justify-end gap-2">
			<Button variant="outline" disabled={saving || formatting} onclick={() => (open = false)}>
				Cancel
			</Button>
			<Button
				variant="outline"
				disabled={loading || saving || formatting}
				onclick={formatYaml}
			>
				{formatting ? 'Validating…' : 'Format / Validate'}
			</Button>
			<Button type="submit" disabled={loading || saving || formatting}>
				{saving
					? 'Saving…'
					: mode === 'create'
						? 'Create job'
						: 'Save changes'}
			</Button>
		</div>
	</form>
</Dialog>
