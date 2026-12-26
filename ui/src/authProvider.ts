import { AuthProvider } from 'react-admin';
import { apiUrl, httpClient } from './dataProvider';

const clearSession = () => {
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
        localStorage.setItem('token', json.token);
        localStorage.setItem('username', json.username);
        localStorage.setItem('role', json.role);
    },
    logout: () => {
        clearSession();
        return Promise.resolve();
    },
    checkAuth: () =>
        localStorage.getItem('token') ? Promise.resolve() : Promise.reject(),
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
    canAccess: async ({ resource, action }) => {
        const role = localStorage.getItem('role');
        if (role === 'admin') return true;
        if (resource === 'users' || resource === 'notifications') return false;
        return role === 'operator' || action === 'list' || action === 'show';
    },
};

export default authProvider;
