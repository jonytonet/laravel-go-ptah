// An administration screen, in the ptah layout. It only answers when its module is on, and the
// server checks who may open it. Published by ptah:install; yours to edit.
import { PtahMenuAdmin } from '@ptah-ui/kit/react';
import { ptahLayout } from '../../../ptah/layout';

export default function Menu({ title, locale }: { title?: string; locale?: string }) {
    if (typeof document !== 'undefined' && title) {
        document.title = title;
    }

    return <PtahMenuAdmin locale={locale} />;
}

Menu.layout = ptahLayout;
