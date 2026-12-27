// The files of the queued exports of who is logged in. Published by ptah:install; yours to edit.
import { PtahExportsPanel } from '@ptah-ui/kit/react';
import { ptahLayout } from '../../ptah/layout';

export default function Exports({ locale }: { locale?: string }) {
    return <PtahExportsPanel locale={locale} />;
}

Exports.layout = ptahLayout;
