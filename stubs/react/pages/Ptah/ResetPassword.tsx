// The page of the link that arrives by email. Published by ptah:install; yours to edit.
import { useState } from 'react';
import { PtahResetPassword, preloadAnswers } from '@ptah-ui/kit/react';
import '@ptah-ui/kit/ui.css';

export default function ResetPassword({ token, email, answers, locale }: { token: string; email?: string; answers?: unknown; locale?: string }) {
    useState(() => preloadAnswers(answers));

    return <PtahResetPassword token={token} email={email ?? ''} locale={locale} />;
}
