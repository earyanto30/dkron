import { AuthProvider } from 'react-admin';
import { apiUrl, httpClient } from './dataProvider';
import { canUseJob, forgetMe, getMe, managedTeams } from './access';

const clearSession = () => {
    forgetMe();
    localStorage.removeItem('token');
    localStorage.removeItem('username');
    localStorage.removeItem('role');
};

const authProvider: AuthProvider = {
    login: async ({ username, password }) => {
        const { json } = await httpClient(`${apiUrl}/login`, {
            method: 'POST',
            body: JSON.stringify({ username, password }),
        });
        forgetMe();
        localStorage.setItem('token', json.token);
        localStorage.setItem('username', json.username);
        localStorage.setItem('role', json.role);
    },
    logout: () => {
        clearSession();
        return Promise.resolve();
    },
    checkAuth: () =>
        localStorage.getItem('token') ? Promise.resolve() : Promise.reject({ message: false }), // without an error, it's a normal visit
    checkError: (error) => {
        if (error.status === 401) {
            clearSession();
            return Promise.reject();
        }
        // other error codes (403, 404, 500, etc): no need to log out
        return Promise.resolve();
    },
    getIdentity: () => {
        const username = localStorage.getItem('username') || '';
        return Promise.resolve({ id: username, fullName: username });
    },
    getPermissions: () => Promise.resolve(localStorage.getItem('role')),
    // Only hides what the user can't do, the server enforces the roles.
    canAccess: async ({ resource, action, record }) => {
        const me = await getMe().catch(() => undefined);
        if (!me) return false;
        if (resource === 'jobs' && record) {
            if (action === 'edit') return canUseJob(record, 'edit');
            if (action === 'delete') return canUseJob(record, 'manage');
        }
        if (me.role === 'admin') return true;
        if (['users', 'teams', 'audit', 'notifications', 'security', 'retention'].includes(resource)) return false;
        if (resource === 'credentials') return managedTeams(me).length > 0;
        return action !== 'create' || managedTeams(me).length > 0;
    },
};

export default authProvider;
