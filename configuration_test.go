package di

import (
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type poolConfiguration struct {
	URL      string
	MaxConns int
}

type configuredPrototype struct {
	_             Scope `di.scope:"prototype"`
	configuration *poolConfiguration
}

func (p *configuredPrototype) Configure(configuration *poolConfiguration) error {
	p.configuration = configuration
	return nil
}

type configurationLookupBean struct {
	prototype *configuredPrototype
}

func (b *configurationLookupBean) Configure(*poolConfiguration) error {
	prototype, err := GetInstanceSafe("prototype")
	if err == nil {
		b.prototype = prototype.(*configuredPrototype)
	}
	return err
}

// Configure is a lifecycle callback, so it may look up beans whose own
// Configure has not run yet without deadlocking the container.
func TestConfigureCanLookUpConfiguredBeans(t *testing.T) {
	defer resetContainer()
	configuration := &poolConfiguration{URL: "postgres://db"}
	require.NoError(t, RegisterBeanConfiguration(configuration))
	_, err := RegisterBean("bean", reflect.TypeFor[*configurationLookupBean]())
	require.NoError(t, err)
	_, err = RegisterBean("prototype", reflect.TypeFor[*configuredPrototype]())
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- InitializeContainer() }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("Configure deadlocked on a bean lookup")
	}
	require.Same(t, configuration, GetInstance("bean").(*configurationLookupBean).prototype.configuration)
}

// Close clears registrations for a fresh cycle, so the next cycle can register
// a configuration of the same type and its beans must receive the new value.
func TestCloseClearsConfigurations(t *testing.T) {
	defer resetContainer()
	for _, url := range []string{"postgres://first", "postgres://second"} {
		configuration := &poolConfiguration{URL: url}
		require.NoError(t, RegisterBeanConfiguration(configuration))
		_, err := RegisterBean("prototype", reflect.TypeFor[*configuredPrototype]())
		require.NoError(t, err)
		require.NoError(t, InitializeContainer())
		require.Same(t, configuration, GetInstance("prototype").(*configuredPrototype).configuration)
		Close()
	}
}

type configureWithoutResult struct{ called bool }

func (b *configureWithoutResult) Configure(*poolConfiguration) { b.called = true }

type configureWithOtherResult struct{ called bool }

func (b *configureWithOtherResult) Configure(*poolConfiguration) int { b.called = true; return 0 }

type configureVariadic struct{ called bool }

func (b *configureVariadic) Configure(...*poolConfiguration) error { b.called = true; return nil }

type configureWithTwoParameters struct{ called bool }

func (b *configureWithTwoParameters) Configure(*poolConfiguration, int) error {
	b.called = true
	return nil
}

// Only Configure methods with the func(T) error signature are configuration
// callbacks. Other methods named Configure are left alone instead of being
// called with the wrong arguments or having their results misread.
func TestConfigureMethodsOfOtherShapesAreNotCalled(t *testing.T) {
	for _, bean := range []any{
		&configureWithoutResult{},
		&configureWithOtherResult{},
		&configureVariadic{},
		&configureWithTwoParameters{},
	} {
		t.Run(reflect.TypeOf(bean).String(), func(t *testing.T) {
			defer resetContainer()
			require.NoError(t, RegisterBeanConfiguration(&poolConfiguration{}))
			require.NoError(t, RegisterBeanConfiguration([]*poolConfiguration{}))
			_, err := RegisterBeanInstance("bean", bean)
			require.NoError(t, err)
			require.NoError(t, InitializeContainer())
			require.False(t, reflect.ValueOf(bean).Elem().FieldByName("called").Bool())
		})
	}
}

type cacheConfiguration struct{ Size int }

type anyConfigurationBean struct{ configuration any }

func (b *anyConfigurationBean) Configure(configuration any) error {
	b.configuration = configuration
	return nil
}

// A Configure method whose parameter accepts several registered configurations
// must fail instead of receiving whichever one map iteration yields first.
func TestAmbiguousConfigurationFailsInitialization(t *testing.T) {
	defer resetContainer()
	require.NoError(t, RegisterBeanConfiguration(&poolConfiguration{}))
	require.NoError(t, RegisterBeanConfiguration(&cacheConfiguration{}))
	_, err := RegisterBean("bean", reflect.TypeFor[*anyConfigurationBean]())
	require.NoError(t, err)
	require.EqualError(t, InitializeContainer(), "more than one configuration found for bean: bean")
}

// A bean that declares Configure needs its configuration. A missing one, or one
// registered with a type that is not assignable to the parameter, must fail
// startup instead of leaving the bean unconfigured.
func TestMissingConfigurationFailsInitialization(t *testing.T) {
	for name, configurations := range map[string][]any{
		"none":       nil,
		"other type": {&cacheConfiguration{}},
		"value type": {poolConfiguration{}},
	} {
		t.Run(name, func(t *testing.T) {
			defer resetContainer()
			for _, configuration := range configurations {
				require.NoError(t, RegisterBeanConfiguration(configuration))
			}
			_, err := RegisterBean("prototype", reflect.TypeFor[*configuredPrototype]())
			require.NoError(t, err)
			require.NoError(t, InitializeContainer())
			_, err = GetInstanceSafe("prototype")
			require.EqualError(t, err, "no configuration found for bean: prototype")
		})
	}
}

// A nil configuration would crash startup or reach Configure as nil, so it is
// rejected at registration.
func TestRegisterBeanConfigurationRejectsNil(t *testing.T) {
	defer resetContainer()
	require.EqualError(t, RegisterBeanConfiguration[any](nil), "bean configuration must not be nil")
	require.EqualError(t, RegisterBeanConfiguration((*poolConfiguration)(nil)), "bean configuration must not be nil")
	require.EqualError(t, RegisterBeanConfiguration(map[string]string(nil)), "bean configuration must not be nil")
	_, err := RegisterBean("bean", reflect.TypeFor[*anyConfigurationBean]())
	require.NoError(t, err)
	require.EqualError(t, InitializeContainer(), "no configuration found for bean: bean")
}
