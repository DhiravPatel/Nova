import { useT } from '@/i18n';
import { Badge, Card, Disclosure, Page, SearchInput, Section, Toolbar, View } from '@/ui';
import type { RoleInfo } from './types.ts';
import { Rights, useParams, useRoles } from './work.tsx';

/** The six built-in roles and what each of them allows (PRM-03). */
export function RolesPage() {
  const t = useT('prm');
  const { p, set } = useParams();
  const search = String(p.search ?? '');
  const words = search.trim().toLowerCase();
  const state = useRoles();
  const fits = (r: RoleInfo) => !words || `${r.name} ${t(`role.${r.name}`)}`.toLowerCase().includes(words) || matching(r).length > 0;
  const matching = (r: RoleInfo) => r.permissions.filter((x) => `${x.allows} ${x.name}`.toLowerCase().includes(words));
  return (
    <Page padded toolbar={<Toolbar label={t('tabs.roles')}><SearchInput label={t('role.search')} value={search} onChange={(v) => set({ search: v || undefined }, { replace: true })} /></Toolbar>}>
      <View state={{ ...state, data: state.data?.filter(fits) }} skeleton="cards" isEmpty={(l) => !l.length} search={{ text: search, clear: () => set({ search: undefined }, { replace: true }) }}>
        {(roles) => (
          <div className="mx-auto max-w-3xl"><Section title={t('tabs.roles')} description={t('role.about')}><div className="grid gap-3">
            {roles.map((r) => (
              <Card key={r.name} title={r.name}>
                <p>{t(`role.${r.name}`)}</p>
                <div className="flex flex-wrap gap-2">
                  <Badge>{t('role.people', { count: r.people })}</Badge>
                  {r.whole && <Badge>{t('role.whole')}</Badge>}
                  {r.needsEnd && <Badge>{t('role.needsEnd')}</Badge>}
                </div>
                {words && matching(r).length
                  ? <Rights title={t('role.found')} list={matching(r)} />
                  : <Disclosure title={t('role.rights', { count: r.permissions.length })}><Rights title={t('role.may')} list={r.permissions} /></Disclosure>}
              </Card>
            ))}
          </div></Section></div>
        )}
      </View>
    </Page>
  );
}
