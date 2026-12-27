import { Admin, Resource, CustomRoutes } from 'react-admin';
import { Route } from "react-router-dom";
import PlayCircleOutlineIcon from '@mui/icons-material/PlayCircleOutline';
import { createHashHistory } from "history";

import jobs from './jobs';
import users from './users';
import notifications from './notifications';
import retention from './retention';
import credentials from './credentials';
import teams from './teams';
import audit from './audit';
import security from './security';
import Account from './account';
import { BusyList } from './executions/BusyList';
import { Layout } from './layout';
import dataProvider from './dataProvider';
import authProvider from './authProvider';
import Dashboard from './dashboard';
import Settings from './settings/Settings';
import LoginPage from './LoginPage';
import { lightTheme } from './theme';

declare global {
    interface Window {
        DKRON_API_URL: string;
        DKRON_LEADER: string;
        DKRON_UNTRIGGERED_JOBS: string;
        DKRON_FAILED_JOBS: string;
        DKRON_SUCCESSFUL_JOBS: string;
        DKRON_TOTAL_JOBS: string;
        DKRON_ACL_ENABLED: boolean;
    }
}

const history = createHashHistory();
 
export const App = () => <Admin
    dashboard={Dashboard}
    loginPage={LoginPage}
    authProvider={window.DKRON_ACL_ENABLED ? authProvider : undefined}
    dataProvider={dataProvider}
    layout={Layout}
    theme={lightTheme}
>

    <Resource name="jobs" {...jobs} />
    <Resource name="busy" options={{ label: 'Running' }} list={BusyList} icon={PlayCircleOutlineIcon} />
    <Resource name="executions" />
    <Resource name="members" />
    <Resource name="credentials" {...credentials} />
    <Resource name="notifications" {...notifications} />
    <Resource name="retention" {...retention} />
    {window.DKRON_ACL_ENABLED ? <Resource name="teams" {...teams} /> : null}
    {window.DKRON_ACL_ENABLED ? <Resource name="users" {...users} /> : null}
    {window.DKRON_ACL_ENABLED ? <Resource name="security" {...security} /> : null}
    {window.DKRON_ACL_ENABLED ? <Resource name="audit" {...audit} /> : null}
    <CustomRoutes>
        <Route path="/settings" element={<Settings />} />
        <Route path="/account" element={<Account />} />
    </CustomRoutes>
</Admin>;
