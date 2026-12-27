// The page of every ptah screen: the listing, the form, and the rest come from the API, by the
// key of the screen. Published by ptah:install; yours to edit.
import { PtahCrud, PtahPageHead, words } from '@ptah-ui/kit/react';
import { ptahLayout } from '../../ptah/layout';

export default function Crud({ screen, title, locale }: { screen: string; title: string; locale?: string }) {
    const crumbs = [{ label: words(locale).dashboard, url: '/dashboard' }, { label: title }];

    return (
        <>
            {title && <PtahPageHead title={title} crumbs={crumbs} />}
            {/* instant: the last listing this tab saw appears at once, and is then refreshed. */}
            <PtahCrud key={screen} screen={screen} locale={locale} instant />
        </>
    );
}

Crud.layout = ptahLayout;
