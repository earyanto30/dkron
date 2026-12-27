import { Box } from '@mui/material';
import { Menu, useCanAccess, useSidebarState } from 'react-admin';

const groups = [
    { title: 'Jobs', resources: ['jobs', 'busy', 'credentials'] },
    { title: 'Settings', resources: ['notifications', 'retention'] },
    { title: 'Users and security', resources: ['users', 'teams', 'security', 'audit'] },
];

const Group = ({ title, resources }: (typeof groups)[number]) => {
    const [open] = useSidebarState();
    // Each item hides itself without access. The access to all the items of a group is the same,
    // except in the first one, where everyone can see the jobs.
    const { canAccess } = useCanAccess({ resource: resources[0], action: 'list' });
    if (!canAccess || (resources[0] === 'users' && !window.DKRON_ACL_ENABLED)) return null;
    return (
        <Box component="li" role="none" sx={{ mt: open ? 2 : 1, pt: open ? 0 : 1, borderTop: open ? 0 : '1px solid rgba(255, 255, 255, 0.2)' }}>
            {open && (
                <Box
                    sx={{
                        px: 2,
                        pb: 0.5,
                        fontSize: '0.7rem',
                        fontWeight: 600,
                        letterSpacing: '0.08em',
                        textTransform: 'uppercase',
                        color: 'rgba(255, 255, 255, 0.65)',
                        whiteSpace: 'nowrap',
                    }}
                >
                    {title}
                </Box>
            )}
            <Box component="ul" role="group" aria-label={title} sx={{ p: 0, m: 0, listStyle: 'none' }}>
                {resources.map(name => <Menu.ResourceItem key={name} name={name} />)}
            </Box>
        </Box>
    );
};

const GroupedMenu = () => (
    <Menu>
        <Menu.DashboardItem />
        {groups.map(group => <Group key={group.title} {...group} />)}
    </Menu>
);

export default GroupedMenu;
