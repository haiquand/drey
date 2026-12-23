/**
 * Copy plain text with the Clipboard API and an `execCommand('copy')` fallback
 * for plain HTTP / non-secure contexts. Returns true only after a real copy.
 */
export async function copyTextToClipboard(text: string): Promise<boolean> {
	if (!text) return false;
	if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
		try {
			await navigator.clipboard.writeText(text);
			return true;
		} catch {
			// Fall through to the legacy DOM copy path.
		}
	}
	if (typeof document === 'undefined') return false;
	const area = document.createElement('textarea');
	area.value = text;
	area.setAttribute('readonly', '');
	area.style.position = 'fixed';
	area.style.opacity = '0';
	area.style.pointerEvents = 'none';
	document.body.appendChild(area);
	let copied = false;
	try {
		area.select();
		area.setSelectionRange(0, area.value.length);
		copied = typeof document.execCommand === 'function' && document.execCommand('copy');
	} catch {
		copied = false;
	} finally {
		area.remove();
	}
	return copied;
}
