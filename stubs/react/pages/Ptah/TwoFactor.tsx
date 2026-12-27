// The page that asks for the two-factor code. The rules are on the server (/ptah/api/auth). Published by ptah:install; yours to edit.
import { useState } from 'react';
import { PtahTwoFactor, preloadAnswers } from '@ptah-ui/kit/react';
import '@ptah-ui/kit/ui.css';

export default function Page({ answers, locale }: { answers?: unknown; locale?: string }) {
    // The answer of GET auth/config that came with the page: its notices only appear once.
    useState(() => preloadAnswers(answers));

    return <PtahTwoFactor locale={locale} />;
}
