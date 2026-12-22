import type { MessageKey } from '$lib/i18n/en';

/** Four-segment password strength score: 0 (empty) to 4 (strong). */
export function passwordStrengthScore(password: string): 0 | 1 | 2 | 3 | 4 {
	if (!password) return 0;
	let score = 0;
	if (password.length >= 8) score += 1;
	if (/[a-z]/.test(password) && /[A-Z]/.test(password)) score += 1;
	if (/\d/.test(password)) score += 1;
	if (/[^A-Za-z0-9]/.test(password)) score += 1;
	if (score === 0) return 1;
	return Math.min(4, score) as 1 | 2 | 3 | 4;
}

export function passwordStrengthKey(score: number): MessageKey {
	if (score <= 1) return 'auth.setup.strengthWeak';
	if (score === 2) return 'auth.setup.strengthFair';
	if (score === 3) return 'auth.setup.strengthGood';
	return 'auth.setup.strengthStrong';
}

export function validateSetupForm(input: {
	username: string;
	password: string;
	confirmPassword: string;
}): {
	usernameError: boolean;
	passwordError: boolean;
	confirmError: boolean;
	valid: boolean;
} {
	const usernameError = input.username.trim().length === 0;
	const passwordError = input.password.length < 8;
	const confirmError = input.confirmPassword !== input.password || input.confirmPassword.length === 0;
	return {
		usernameError,
		passwordError,
		confirmError,
		valid: !usernameError && !passwordError && !confirmError
	};
}

export function authErrorText(error: string | null, translate: (key: MessageKey) => string): string {
	if (!error) return '';
	if (error.startsWith('auth.error.')) return translate(error as MessageKey);
	return error;
}
