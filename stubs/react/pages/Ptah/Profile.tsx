// The profile of who is logged in, in the ptah layout. Published by ptah:install; yours to edit.
import { useMemo } from 'react';
import { PtahApi, PtahPageHead, PtahProfile, words } from '@ptah-ui/kit/react';
import { ptahLayout } from '../../ptah/layout';

export default function Profile({ locale }: { locale?: string }) {
    const api = useMemo(() => new PtahApi(), []);
    const t = words(locale);

    return (
        <>
            <PtahPageHead title={t.profileTitle} subtitle={t.profileSubtitle} />
            <PtahProfile api={api} locale={locale} />
        </>
    );
}

Profile.layout = ptahLayout;
