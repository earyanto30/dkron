import { useEffect, useState } from 'react';
import { apiUrl, httpClient } from './dataProvider';

export interface Me {
    username: string;
    role: 'admin' | 'user';
    teams: Record<string, 'view' | 'run' | 'manage'>;
}

export const levelChoices = [
    { id: 'view', name: 'Can view' },
    { id: 'run', name: 'Can run' },
    { id: 'manage', name: 'Can manage' },
];

export const executorChoices = [
    'shell', 'http', 'docker', 'kubernetes', 'python', 'grpc', 'kafka', 'nats', 'rabbitmq', 'gcppubsub',
];

let cached: { me: Promise<Me>; at: number } | undefined;

export const forgetMe = () => {
    cached = undefined;
};

// Admins can change the access of a user at any time, so it is only kept for a while.
export const getMe = () => {
    if (!cached || Date.now() - cached.at > 30000) {
        const me: Promise<Me> = httpClient(`${apiUrl}/me`).then(({ json }) => json);
        cached = { me, at: Date.now() };
        me.catch(forgetMe);
    }
    return cached.me;
};

export const managedTeams = (me: Me) =>
    Object.keys(me.teams).filter(team => me.teams[team] === 'manage');

// The API tells what the user can do with each job, unless authentication is disabled.
export const canUseJob = (record: any, action: 'view' | 'run' | 'manage' | 'edit') =>
    !record?.allowed_actions || record.allowed_actions.includes(action);

// Returns undefined while loading, and always when authentication is disabled.
export const useAccess = () => {
    const [access, setAccess] = useState<{
        me: Me;
        users: string[];
        teams: string[];
        admin_executors: string[];
        min_password_length: number;
    }>();
    useEffect(() => {
        if (!window.DKRON_ACL_ENABLED) return;
        Promise.all([getMe(), httpClient(`${apiUrl}/access-options`)]).then(
            ([me, { json }]) => setAccess({ me, ...json }),
            () => undefined // the requests of the page itself show the error
        );
    }, []);
    return access;
};
