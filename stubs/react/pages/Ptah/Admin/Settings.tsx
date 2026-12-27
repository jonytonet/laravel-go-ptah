// An administration screen, in the ptah layout. It only answers when its module is on, and the
// server checks who may open it. Published by ptah:install; yours to edit.
import { PtahSettings } from '@ptah-ui/kit/react';
import { ptahLayout } from '../../../ptah/layout';

export default function Settings({ title, locale }: { title?: string; locale?: string }) {
    if (typeof document !== 'undefined' && title) {
        document.title = title;
    }

    return <PtahSettings locale={locale} />;
}

Settings.layout = ptahLayout;
