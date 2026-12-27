import { useEffect, useState } from 'react';
import { Box, Card, CardContent, Typography } from '@mui/material';
import { List, Datagrid, TextField, Title } from 'react-admin';
import { TagsField } from '../TagsField';
import Leader from './Leader';
import FailedJobs from './FailedJobs';
import SuccessfulJobs from './SuccessfulJobs';
import UntriggeredJobs from './UntriggeredJobs';
import TotalJobs from './TotalJobs';
import DnsIcon from '@mui/icons-material/Dns';
import ExecutionStatsChart from './ExecutionStatsChart';
import DashboardOutlinedIcon from '@mui/icons-material/DashboardOutlined';
import { PageContainer, PageHeader } from '../layout/Page';
import { apiUrl, httpClient } from '../dataProvider';

const selectRowDisabled = () => false;

const fakeProps = {
    basePath: "/members",
    count: 10,
    hasCreate: false,
    hasEdit: false,
    hasList: true,
    hasShow: false,
    location: { pathname: "/", search: "", hash: "", state: undefined },
    match: { path: "/", url: "/", isExact: true, params: {} },
    options: {},
    permissions: null,
    resource: "members"
};

const pageSummary = {
    leader: window.DKRON_LEADER || 'devel',
    total: window.DKRON_TOTAL_JOBS || '0',
    success: window.DKRON_SUCCESSFUL_JOBS || '0',
    failed: window.DKRON_FAILED_JOBS || '0',
    untriggered: window.DKRON_UNTRIGGERED_JOBS || '0',
};

const countJobs = async (status: string) => {
    const { headers } = await httpClient(`${apiUrl}/jobs?status=${status}&_start=0&_end=0`);
    return headers.get('x-total-count') || '0';
};

// With authentication enabled the page is served before login, without cluster data.
const useSummary = () => {
    const [summary, setSummary] = useState(
        window.DKRON_ACL_ENABLED
            ? { leader: '…', total: '…', success: '…', failed: '…', untriggered: '…' }
            : pageSummary
    );
    useEffect(() => {
        if (!window.DKRON_ACL_ENABLED) return;
        const set = (key: string) => (value: string) =>
            setSummary(current => ({ ...current, [key]: value }));
        const load = (key: string, value: Promise<string>) =>
            value.then(set(key), () => set(key)('unavailable'));
        load('leader', httpClient(`${apiUrl}/leader`).then(({ json }) => json.Name));
        load('total', countJobs(''));
        load('success', countJobs('success'));
        load('failed', countJobs('failed'));
        load('untriggered', countJobs('untriggered'));
    }, []);
    return summary;
};

const Dashboard = () => {
    const summary = useSummary();
    return (
        <PageContainer>
            <Title title="Dashboard" />
            <PageHeader
                icon={DashboardOutlinedIcon}
                title="Dashboard"
                description="Monitor your distributed job scheduler at a glance."
                color="#1a365d"
            />

            <Box
                sx={{
                    display: 'grid',
                    gridTemplateColumns: {
                        xs: '1fr',
                        sm: 'repeat(2, 1fr)',
                        md: 'repeat(3, 1fr)',
                        lg: 'repeat(5, 1fr)'
                    },
                    gap: { xs: 2, md: 3 },
                    mb: { xs: 3, md: 4 }
                }}
            >
                <Leader value={summary.leader} />
                <TotalJobs value={summary.total} />
                <SuccessfulJobs value={summary.success} />
                <FailedJobs value={summary.failed} />
                <UntriggeredJobs value={summary.untriggered} />
            </Box>

            <Box sx={{ mb: { xs: 3, md: 4 } }}>
                <ExecutionStatsChart />
            </Box>

            <Card>
                <Box
                    sx={{
                        p: { xs: 2, sm: 3 },
                        borderBottom: '1px solid',
                        borderColor: 'divider',
                        display: 'flex',
                        alignItems: 'center',
                        gap: 2
                    }}
                >
                    <Box
                        sx={{
                            width: 44,
                            height: 44,
                            borderRadius: 2,
                            background: 'linear-gradient(135deg, #1a365d 0%, #2c5282 100%)',
                            display: 'flex',
                            alignItems: 'center',
                            justifyContent: 'center',
                            color: 'white',
                            boxShadow: '0 4px 6px -1px rgba(26, 54, 93, 0.2)',
                        }}
                    >
                        <DnsIcon />
                    </Box>
                    <Box>
                        <Typography
                            variant="h6"
                            sx={{ fontWeight: 600, color: 'text.primary' }}
                        >
                            Cluster Nodes
                        </Typography>
                        <Typography
                            variant="body2"
                            sx={{ color: 'text.secondary' }}
                        >
                            Active members in your Dkron cluster
                        </Typography>
                    </Box>
                </Box>
                <CardContent sx={{ p: 0, '&:last-child': { pb: 0 } }}>
                    <List {...fakeProps} title={false} actions={false}>
                        <Datagrid
                            isRowSelectable={selectRowDisabled}
                            bulkActionButtons={false}
                            sx={{
                                '& .RaDatagrid-headerCell': {
                                    backgroundColor: '#f7fafc',
                                    fontWeight: 600,
                                    color: '#4a5568',
                                    fontSize: '0.75rem',
                                    textTransform: 'uppercase',
                                    letterSpacing: '0.05em',
                                },
                                '& .RaDatagrid-rowCell': {
                                    borderBottom: '1px solid #e2e8f0',
                                }
                            }}
                        >
                            <TextField source="Name" sortable={false} />
                            <TextField source="Addr" label="Address" sortable={false} />
                            <TextField source="Port" sortable={false} />
                            <TextField label="Status" source="statusText" sortable={false} />
                            <TagsField label="Tags" />
                        </Datagrid>
                    </List>
                </CardContent>
            </Card>
        </PageContainer>
    );
};

export default Dashboard;
