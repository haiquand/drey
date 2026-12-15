<script lang="ts">
	import Alert from '$lib/components/Alert.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import { Label } from '$lib/components/ui/label';
	import { Textarea } from '$lib/components/ui/textarea';

	interface Props {
		open?: boolean;
		busy?: boolean;
		error?: string | null;
		onImport: (yaml: string) => Promise<boolean>;
	}

	let { open = $bindable(false), busy = false, error = null, onImport }: Props = $props();

	let yaml = $state('');
	let localError = $state<string | null>(null);

	async function loadFile(event: Event): Promise<void> {
		const input = event.currentTarget as HTMLInputElement;
		const file = input.files?.[0];
		if (!file) return;
		try {
			yaml = await file.text();
			localError = null;
		} catch (readError) {
			localError = readError instanceof Error ? readError.message : 'Could not read the file.';
		}
		input.value = '';
	}

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (yaml.trim() === '') {
			localError = 'Paste a Job YAML document first.';
			return;
		}
		localError = null;
		const imported = await onImport(yaml);
		if (imported) {
			yaml = '';
			open = false;
		}
	}
</script>

<Dialog
	bind:open
	title="Import job YAML"
	description="Paste or load a version 1 Job YAML document. Backup and hook references are resolved by name."
	maxWidth="max-w-2xl"
>
	<form class="space-y-4" onsubmit={submit}>
		<div class="space-y-2">
			<div class="flex flex-wrap items-center justify-between gap-2">
				<Label for="job-yaml-import">Job YAML</Label>
				<label class="cursor-pointer text-xs font-medium text-indigo-600 hover:underline dark:text-indigo-300">
					Load from file
					<input class="sr-only" type="file" accept=".yaml,.yml,text/yaml" onchange={loadFile} />
				</label>
			</div>
			<Textarea
				id="job-yaml-import"
				class="min-h-[18rem] font-mono text-xs leading-relaxed"
				placeholder={`version: 1\nname: nightly-photos\nsteps:\n  - id: run_photos\n    uses: backup\n    with:\n      backup_name: photos-daily`}
				bind:value={yaml}
				spellcheck={false}
			/>
			<p class="text-xs text-slate-500 dark:text-slate-400">
				Uses actions must be registered presets (currently only <span class="font-mono">backup</span>).
				Arbitrary shell commands are rejected.
			</p>
		</div>
		{#if localError}<Alert variant="error" title="YAML not imported">{localError}</Alert>{/if}
		{#if error}<Alert variant="error" title="YAML not imported">{error}</Alert>{/if}
		<div class="flex justify-end gap-2">
			<Button variant="outline" disabled={busy} onclick={() => (open = false)}>Cancel</Button>
			<Button type="submit" disabled={busy}>{busy ? 'Importing…' : 'Import job'}</Button>
		</div>
	</form>
</Dialog>
