// The page of a panel: a screen of cards that a plugin fills, such as the health of the application.
// Published by ptah:install; yours to edit.
import { PtahPageHead, PtahPanel, words } from '@ptah-ui/kit/react';
import { ptahLayout } from '../../ptah/layout';

export default function Panel({ screen, title, locale }: { screen: string; title: string; locale?: string }) {
    const crumbs = [{ label: words(locale).dashboard, url: '/dashboard' }, { label: title }];

    return (
        <>
            {title && <PtahPageHead title={title} crumbs={crumbs} />}
            <PtahPanel key={screen} screen={screen} locale={locale} />
        </>
    );
}

Panel.layout = ptahLayout;
