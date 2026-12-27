import { useEffect, useState } from 'react';
import {
    CanAccess,
    NumberInput,
    SaveButton,
    SimpleForm,
    Title,
    Toolbar,
    maxValue,
    minValue,
    required,
    useNotify,
} from 'react-admin';
import { Alert, Card } from '@mui/material';
import HistoryIcon from '@mui/icons-material/AutoDelete';
import { PageContainer, PageHeader } from '../layout/Page';
import { apiUrl, httpClient } from '../dataProvider';

const url = `${apiUrl}/retention`;

const RetentionForm = () => {
    const notify = useNotify();
    const [settings, setSettings] = useState<any>();
    const [error, setError] = useState<string>();

    useEffect(() => {
        httpClient(url).then(({ json }) => setSettings(json), e => setError(e.message));
    }, []);

    const save = ({ max_executions, max_days }: any) =>
        httpClient(url, { method: 'PUT', body: JSON.stringify({ max_executions, max_days }) }).then(
            ({ json }) => {
                setSettings(json);
                notify('History limits saved', { type: 'success' });
            },
            e => notify(e.message, { type: 'error' })
        );

    if (error) return <Alert severity="error">{error}</Alert>;
    if (!settings) return null;
    return (
        <Card sx={{ maxWidth: 900 }}>
            <SimpleForm record={{ id: 'settings', ...settings }} onSubmit={save} toolbar={<Toolbar><SaveButton /></Toolbar>}>
                <NumberInput
                    source="max_executions"
                    label="Executions to keep of each job"
                    helperText="From 1 to 1000. A run on several nodes counts once for each node. High numbers use more memory."
                    min={1}
                    max={1000}
                    step={1}
                    validate={[required(), minValue(1), maxValue(1000)]}
                    fullWidth
                />
                <NumberInput
                    source="max_days"
                    label="Days to keep them"
                    helperText="Older executions are deleted every hour, even if there are few. Use 0 to keep them without a time limit."
                    min={0}
                    max={3650}
                    step={1}
                    validate={[required(), minValue(0), maxValue(3650)]}
                    fullWidth
                />
                <Alert severity="warning" sx={{ width: '100%', boxSizing: 'border-box' }}>
                    Saving lower limits deletes the older executions and their output now, and they can't be recovered.
                    The last run of each job is always kept, and jobs with their own limits don't change.
                </Alert>
            </SimpleForm>
        </Card>
    );
};

const Retention = () => (
    <PageContainer>
        <Title title="Job history" />
        <PageHeader icon={HistoryIcon} title="Job history" description="How long the executions of jobs and their output are kept." />
        <CanAccess
            resource="retention"
            action="list"
            accessDenied={<Alert severity="error">Only admins can change how long the history is kept.</Alert>}
        >
            <RetentionForm />
        </CanAccess>
    </PageContainer>
);

const retention = { list: Retention, icon: HistoryIcon, options: { label: 'Job history' } };

export default retention;
